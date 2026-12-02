FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/fleetd ./cmd/fleetd \
 && CGO_ENABLED=0 go build -trimpath -o /out/robotsim ./cmd/robotsim

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/fleetd /out/robotsim /usr/local/bin/
ENTRYPOINT ["fleetd"]
