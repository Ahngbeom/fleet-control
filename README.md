# fleet-control

제조사가 다른 로봇을 한 서버에서 관제하는 Go 서버다. 로봇의 상태는 MQTT로 받고, 임무 명령은 gRPC 양방향 스트림으로 내리고, 운영자는 REST API로 조작한다.

실제 로봇 대신 시뮬레이터(`robotsim`)가 같은 프로토콜로 붙는다. 로봇 500대가 초당 5,000건의 상태를 보내는 조건에서 거부 0건, 임무 500건 완료를 확인했다([부하 측정](#부하-측정)).

```mermaid
flowchart LR
  subgraph robots["로봇 (제조사 alpha, bravo)"]
    R[robotsim]
  end
  R -- "상태·위치 (MQTT QoS 0)<br/>접속 여부 (retained, last-will)" --> B[MQTT 브로커]
  B --> I[ingest<br/>제조사 어댑터]
  I --> S[(Redis<br/>최신 상태)]
  R <-- "명령·응답 (gRPC 양방향 스트림)" --> L[link]
  L <--> C[control<br/>임무 워크플로]
  C --> P[(PostgreSQL<br/>임무·이력)]
  O[운영자] -- "REST + JWT" --> A[api]
  A --> S
  A --> C
```

## 실행

Go 1.26만 있으면 된다. 브로커는 서버에 내장된 것을 쓰고 저장소는 메모리를 쓴다.

```sh
export FLEET_JWT_SECRET=$(openssl rand -hex 32)
export FLEET_USERS=ops:change-me:operator,guest:change-me-too:viewer
export FLEET_EMBEDDED_BROKER=127.0.0.1:1883

go run ./cmd/fleetd                      # 터미널 1
go run ./cmd/robotsim -n 10              # 터미널 2 (같은 FLEET_JWT_SECRET 필요)
```

```sh
TOKEN=$(curl -s localhost:8080/v1/auth/token \
  -d '{"username":"ops","password":"change-me"}' | jq -r .token)

curl -s -H "Authorization: Bearer $TOKEN" localhost:8080/v1/robots | jq '.robots[0]'

curl -s -H "Authorization: Bearer $TOKEN" localhost:8080/v1/missions \
  -d '{"robot_id":"sim-alpha-000","target":{"x":10,"y":10}}'
```

Redis와 PostgreSQL을 붙이려면 `FLEET_REDIS_ADDR`, `FLEET_DATABASE_URL`을 준다. 브로커·Redis·PostgreSQL·서버·로봇 20대를 한 번에 띄우는 구성은 `deploy/docker-compose.yml`에 있다.

## API

| 메서드와 경로 | 권한 | 동작 |
|---|---|---|
| `POST /v1/auth/token` | 없음 | 로그인, JWT 발급 |
| `GET /v1/robots` | viewer | 전체 로봇의 최신 상태 |
| `GET /v1/robots/{id}` | viewer | 로봇 한 대의 상태 |
| `GET /v1/robots/{id}/missions` | viewer | 로봇의 임무 목록(최신순 50건) |
| `POST /v1/missions` | operator | 이동 임무 생성 |
| `GET /v1/missions/{id}` | viewer | 임무와 상태 변경 이력 |
| `POST /v1/missions/{id}/cancel` | operator | 임무 취소 |
| `GET /healthz`, `GET /metrics` | 없음 | 상태 확인, Prometheus 지표 |

오류는 `{"error":{"code":"ROBOT_BUSY","message":"..."}}` 형태로 돌려준다. 내부 원인은 로그에만 남긴다.

## 설계 결정

### 상태는 MQTT, 명령은 gRPC

두 채널은 따로 끊긴다. 명령 스트림이 끊겨도 로봇 위치는 계속 들어오고, 그 반대도 같다. API는 로봇마다 `online`(상태 보고 중)과 `linked`(명령 가능)를 따로 보여 준다.

- 상태 보고는 잦고 한두 건 잃어도 다음 보고가 덮어쓰므로 QoS 0으로 받는다.
- 명령은 잃으면 안 되고 응답이 필요하므로 스트림에서 ack를 받는다.

### 제조사 차이는 어댑터에서 끝난다

`alpha`는 미터·라디안·배터리 0~100·상태 문자열을, `bravo`는 밀리미터·도·충전율 0~1·모드 번호를 보낸다. `internal/adapter`가 둘을 같은 도메인 값으로 바꾸고, 그 뒤의 저장·임무·API 코드는 제조사를 모른다. 제조사를 추가할 때 바꾸는 곳은 `Decoder` 구현 하나다.

로봇 ID는 페이로드가 아닌 토픽에서 읽는다. 브로커 ACL로 로봇이 자기 토픽에만 발행하게 막을 수 있기 때문이다.

### 임무 상태 전이

```mermaid
stateDiagram-v2
  [*] --> PENDING
  PENDING --> DISPATCHED: 스트림으로 전송
  DISPATCHED --> PENDING: ack 전에 스트림 끊김
  DISPATCHED --> ACCEPTED: 로봇 수락
  DISPATCHED --> REJECTED: 로봇 거절
  ACCEPTED --> IN_PROGRESS: 이동 시작
  IN_PROGRESS --> COMPLETED
  IN_PROGRESS --> FAILED
  PENDING --> CANCELED
  DISPATCHED --> CANCELED
  ACCEPTED --> CANCELED
  IN_PROGRESS --> CANCELED
```

- 명령 스트림이 없는 로봇에도 임무를 만들 수 있다. `PENDING`으로 기다리다가 로봇이 연결되면 나간다.
- ack를 받기 전에 스트림이 끊기면 `PENDING`으로 되돌려 재연결 때 다시 보낸다. 로봇이 이미 수락한 임무는 되돌리지 않는다. 로봇은 스트림 없이도 계속 움직이고 재연결 후 결과를 보고한다.
- 전이 검사와 갱신은 한 SQL 문으로 한다(`UPDATE ... WHERE status = ANY(허용된 이전 상태)`). 취소와 완료가 동시에 와도 하나만 성공한다.
- 로봇은 자기 임무만 보고할 수 있다.

### 로봇당 진행 중 임무 하나를 DB가 보장한다

```sql
CREATE UNIQUE INDEX missions_one_active_per_robot ON missions (robot_id)
  WHERE status IN ('PENDING', 'DISPATCHED', 'ACCEPTED', 'IN_PROGRESS');
```

애플리케이션에서 조회 후 삽입하면 동시 요청 둘이 모두 통과할 수 있다. 부분 유니크 인덱스는 그 틈이 없다.

### 온라인 판정은 두 신호를 함께 본다

- last-will: 로봇 연결이 끊기면 브로커가 `offline`을 대신 발행한다.
- 보고 시각: 연결은 살아 있는데 보고가 멈춘 로봇을 `FLEET_STALE_AFTER`(기본 5초)로 잡는다.

접속 여부 메시지는 retained라서 서버가 재시작해도 구독하는 순간 다시 받는다.

### 인증

- 운영자: JWT(HS256). 서명 방식을 고정해 `alg: none` 토큰을 거부한다. `viewer`는 조회만, `operator`는 임무 생성·취소까지 한다.
- 로봇: 로봇 ID에서 HMAC으로 유도한 토큰. 로봇을 등록할 때 DB 행이 필요 없고, 토큰이 새도 그 로봇 하나만 노출된다.
- 기본 계정과 기본 비밀값은 없다. `FLEET_JWT_SECRET`(32바이트 이상)과 `FLEET_USERS`가 없으면 서버가 뜨지 않는다.

## 테스트

```sh
make test        # 전체. PostgreSQL 계약 테스트 포함
make test-short  # PostgreSQL 없이
```

| 대상 | 방식 |
|---|---|
| 저장소 | 메모리 구현과 실제 구현(Redis, PostgreSQL)에 같은 계약 테스트를 돌린다. PostgreSQL은 테스트가 실제 바이너리를 내려받아 띄운다 |
| 임무 워크플로 | 스트림 끊김 후 재전송, 수락된 임무 유지, 남의 임무 보고 거부 |
| E2E | 실제 MQTT 브로커, gRPC·HTTP 리스너, 시뮬레이터로 임무 완료·대기·취소·권한·오프라인 전환 |

## 부하 측정

`scripts/load.sh`가 서버와 시뮬레이터를 실제 프로세스로 띄우고 로봇마다 임무를 하나씩 준 뒤 서버 지표를 읽는다. Apple M2 Pro(10코어) 한 대에서 서버·브로커·로봇·Redis를 모두 돌린 결과다.

| 로봇 | 보고 주기 | 저장소 | 초당 저장 | 거부 | 임무 완료 | 서버 메모리 |
|---|---|---|---|---|---|---|
| 100대 | 100ms | 메모리 | 1,009건 | 0 | 100 / 100 | 60MB |
| 100대 | 100ms | Redis | 963건 | 0 | 100 / 100 | 62MB |
| 500대 | 100ms | Redis | 5,072건 | 0 | 500 / 500 | 188MB |

보낸 양을 모두 저장했다는 뜻이며 서버의 한계 처리량은 아니다. 한계는 측정하지 않았다. 초당 건수는 초 단위로 잰 구간으로 나눈 값이라 1초 안팎의 오차가 있다. 임무 저장소는 세 경우 모두 메모리였다.

## 한계

- 로봇은 시뮬레이터뿐이다. 실제 로봇이나 ROS와 연동하지 않았다.
- 서버 한 대를 전제한다. 명령 스트림 목록이 프로세스 메모리에 있어, 여러 대로 늘리려면 로봇이 붙은 서버로 명령을 보내는 경로가 필요하다.
- MQTT 메시지를 도착 순서대로 한 번에 하나씩 처리한다. 같은 로봇의 옛 보고가 새 보고를 덮어쓰지 않게 하려는 선택이고, 처리량의 상한이 된다.
- gRPC TLS는 인증서를 주어야 켜진다(`FLEET_GRPC_TLS_CERT`, `FLEET_GRPC_TLS_KEY`). 없으면 평문으로 뜨고 시작할 때 경고를 남긴다. TLS 경로는 테스트하지 않았다.
- 내장 브로커와 `deploy/mosquitto.conf`는 누구나 접속할 수 있다. 로봇별 계정과 토픽 ACL은 구성하지 않았다.
- `deploy/docker-compose.yml`과 `Dockerfile`은 실행해 보지 않았다.
- VDA 5050 같은 표준 인터페이스를 따르지 않고 자체 메시지 형식을 쓴다.

## 구조

| 경로 | 역할 |
|---|---|
| `proto/fleet/v1/link.proto` | 명령 스트림 정의. 생성 코드는 `gen/` |
| `internal/domain` | 로봇·임무 모델과 상태 전이 규칙 |
| `internal/adapter` | 제조사별 페이로드 변환 |
| `internal/ingest` | MQTT 수신 |
| `internal/state` | 로봇 최신 상태 저장(메모리, Redis) |
| `internal/mission` | 임무·이력 저장(메모리, PostgreSQL) |
| `internal/control` | 임무 전송·재전송·취소 |
| `internal/link` | gRPC 스트림과 연결 관리 |
| `internal/api`, `internal/auth` | REST API, JWT·로봇 토큰 |
| `internal/sim`, `cmd/robotsim` | 로봇 시뮬레이터 |
| `internal/app`, `cmd/fleetd` | 서버 조립과 진입점 |
