package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TokenTTL is how long an issued session token stays valid.
const TokenTTL = 24 * time.Hour

// CookieName is the session cookie name.
const CookieName = "resberry_session"

// TokenManager issues and verifies HS256 JWTs signed with the config's
// jwt_secret.
type TokenManager struct {
	secret []byte
	now    func() time.Time
}

func NewTokenManager(secret string) *TokenManager {
	return &TokenManager{secret: []byte(secret), now: time.Now}
}

// claims adds the session epoch to the registered claims. A token is only
// accepted while its epoch equals the server's current one, which is how
// logout and password changes revoke every outstanding token at once.
type claims struct {
	Epoch int64 `json:"ep"`
	jwt.RegisteredClaims
}

// Issue returns a signed JWT for the given subject (admin username) bound to
// the given session epoch.
func (m *TokenManager) Issue(subject string, epoch int64) (string, time.Time, error) {
	exp := m.now().Add(TokenTTL)
	c := claims{
		Epoch: epoch,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   subject,
			IssuedAt:  jwt.NewNumericDate(m.now()),
			ExpiresAt: jwt.NewNumericDate(exp),
			Issuer:    "resberryd",
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(m.secret)
	return signed, exp, err
}

// Verify parses and validates a token, returning its subject and epoch. The
// caller compares both against the current admin user and session epoch.
func (m *TokenManager) Verify(token string) (subject string, epoch int64, err error) {
	c := &claims{}
	parsed, err := jwt.ParseWithClaims(token, c, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return m.secret, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("resberryd"), jwt.WithTimeFunc(m.now))
	if err != nil {
		return "", 0, err
	}
	if !parsed.Valid {
		return "", 0, errors.New("invalid token")
	}
	return c.Subject, c.Epoch, nil
}
