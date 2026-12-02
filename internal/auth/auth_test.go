package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func newAuth(t *testing.T) *Authenticator {
	t.Helper()
	users, err := ParseUsers("ops:pw1:operator, guest:pw2:viewer")
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewAuthenticator(testSecret, users, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestLoginAndVerify(t *testing.T) {
	a := newAuth(t)
	token, _, err := a.Login("guest", "pw2")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := a.Verify(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Subject != "guest" || claims.Role != RoleViewer {
		t.Errorf("claims: %+v", claims)
	}
	if claims.Role.Allows(RoleOperator) {
		t.Error("a viewer must not pass an operator check")
	}
	if !RoleOperator.Allows(RoleViewer) {
		t.Error("an operator must pass a viewer check")
	}
}

func TestLoginRejectsWrongPasswordAndUnknownUser(t *testing.T) {
	a := newAuth(t)
	for _, c := range [][2]string{{"ops", "wrong"}, {"nobody", "pw1"}, {"nobody", ""}} {
		if _, _, err := a.Login(c[0], c[1]); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("login %q/%q: got %v", c[0], c[1], err)
		}
	}
}

func TestVerifyRejectsExpiredForgedAndUnsignedTokens(t *testing.T) {
	a := newAuth(t)
	token, _, _ := a.Login("ops", "pw1")

	late := newAuth(t)
	late.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if _, err := late.Verify(token); err == nil {
		t.Error("expired token accepted")
	}

	other, _ := NewAuthenticator("ffffffffffffffffffffffffffffffff", nil, time.Hour)
	if _, err := other.Verify(token); err == nil {
		t.Error("token signed with another key accepted")
	}

	unsigned, _ := jwt.NewWithClaims(jwt.SigningMethodNone, Claims{
		Role:             RoleOperator,
		RegisteredClaims: jwt.RegisteredClaims{Subject: "ops", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if _, err := a.Verify(unsigned); err == nil {
		t.Error(`"alg":"none" token accepted`)
	}
}

func TestRobotTokenIsBoundToTheRobot(t *testing.T) {
	a := newAuth(t)
	if !a.VerifyRobot("r1", a.RobotToken("r1")) {
		t.Error("own token rejected")
	}
	if a.VerifyRobot("r2", a.RobotToken("r1")) {
		t.Error("one robot's token worked for another")
	}
}

func TestShortSecretIsRefused(t *testing.T) {
	if _, err := NewAuthenticator("short", nil, time.Hour); err == nil {
		t.Error("short secret accepted")
	}
}
