// Package auth covers both callers: operators, who log in and carry a JWT,
// and robots, which carry a token derived from their id.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type Role string

const (
	RoleViewer   Role = "viewer"
	RoleOperator Role = "operator"
)

// Allows reports whether a caller with this role may do what need requires.
func (r Role) Allows(need Role) bool {
	return r == RoleOperator || r == need
}

type User struct {
	Name     string
	Password string
	Role     Role
}

// ParseUsers reads "name:password:role,name:password:role".
func ParseUsers(spec string) ([]User, error) {
	var users []User
	for _, entry := range strings.Split(spec, ",") {
		parts := strings.Split(strings.TrimSpace(entry), ":")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
			return nil, fmt.Errorf("user entry must be name:password:role")
		}
		role := Role(parts[2])
		if role != RoleViewer && role != RoleOperator {
			return nil, fmt.Errorf("user %q: unknown role %q", parts[0], parts[2])
		}
		users = append(users, User{Name: parts[0], Password: parts[1], Role: role})
	}
	return users, nil
}

var ErrInvalidCredentials = errors.New("invalid credentials")

type Claims struct {
	Role Role `json:"role"`
	jwt.RegisteredClaims
}

type Authenticator struct {
	secret []byte
	users  map[string]User
	ttl    time.Duration
	now    func() time.Time
}

func NewAuthenticator(secret string, users []User, ttl time.Duration) (*Authenticator, error) {
	if len(secret) < 32 {
		return nil, errors.New("signing secret must be at least 32 bytes")
	}
	a := &Authenticator{secret: []byte(secret), users: map[string]User{}, ttl: ttl, now: time.Now}
	for _, u := range users {
		a.users[u.Name] = u
	}
	return a, nil
}

func (a *Authenticator) Login(name, password string) (string, time.Time, error) {
	u, known := a.users[name]
	// Compare even for an unknown name so the response time does not reveal
	// which names exist.
	match := subtle.ConstantTimeCompare([]byte(password), []byte(u.Password)) == 1
	if !known || !match {
		return "", time.Time{}, ErrInvalidCredentials
	}
	expires := a.now().Add(a.ttl)
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{
		Role: u.Role,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   u.Name,
			IssuedAt:  jwt.NewNumericDate(a.now()),
			ExpiresAt: jwt.NewNumericDate(expires),
		},
	})
	signed, err := token.SignedString(a.secret)
	return signed, expires, err
}

func (a *Authenticator) Verify(token string) (Claims, error) {
	var claims Claims
	_, err := jwt.ParseWithClaims(token, &claims,
		func(*jwt.Token) (any, error) { return a.secret, nil },
		// Pinning the method rejects "alg":"none" and key-confusion tokens.
		jwt.WithValidMethods([]string{"HS256"}),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(a.now),
	)
	if err != nil {
		return Claims{}, err
	}
	return claims, nil
}

// RobotToken derives a robot's credential from its id, so provisioning a
// robot needs no database row and a leaked token exposes one robot only.
func (a *Authenticator) RobotToken(robotID string) string {
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte("robot:" + robotID))
	return hex.EncodeToString(mac.Sum(nil))
}

func (a *Authenticator) VerifyRobot(robotID, token string) bool {
	return hmac.Equal([]byte(a.RobotToken(robotID)), []byte(token))
}
