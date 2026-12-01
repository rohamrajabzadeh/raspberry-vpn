package auth

import (
	"testing"
	"time"
)

func TestHashVerifyRoundtrip(t *testing.T) {
	hash, err := HashPassword("s3cret-pass")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := VerifyPassword("s3cret-pass", hash)
	if err != nil || !ok {
		t.Fatalf("verify correct = (%v, %v), want (true, nil)", ok, err)
	}
	ok, _ = VerifyPassword("wrong", hash)
	if ok {
		t.Error("verify wrong password returned true")
	}
}

func TestVerifyRejectsGarbage(t *testing.T) {
	if _, err := VerifyPassword("x", "not-a-hash"); err == nil {
		t.Error("expected error for malformed hash")
	}
}

func TestTokenRoundtrip(t *testing.T) {
	m := NewTokenManager("supersecretkey-supersecretkey")
	tok, exp, err := m.Issue("admin", 7)
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(exp) < 23*time.Hour {
		t.Errorf("exp too soon: %v", exp)
	}
	sub, epoch, err := m.Verify(tok)
	if err != nil || sub != "admin" || epoch != 7 {
		t.Fatalf("verify = (%q, %d, %v), want (admin, 7, nil)", sub, epoch, err)
	}
}

func TestTokenRejectsWrongSecret(t *testing.T) {
	a := NewTokenManager("secret-a-secret-a-secret-a")
	b := NewTokenManager("secret-b-secret-b-secret-b")
	tok, _, _ := a.Issue("admin", 0)
	if _, _, err := b.Verify(tok); err == nil {
		t.Error("token verified under wrong secret")
	}
}

func TestTokenRejectsExpired(t *testing.T) {
	m := NewTokenManager("secret-secret-secret-secret")
	past := time.Now().Add(-48 * time.Hour)
	m.now = func() time.Time { return past }
	tok, _, _ := m.Issue("admin", 0)
	m.now = time.Now // verify in the present
	if _, _, err := m.Verify(tok); err == nil {
		t.Error("expired token verified")
	}
}

func TestRateLimiter(t *testing.T) {
	base := time.Now()
	clock := base
	r := NewRateLimiter(3, 5*time.Minute)
	r.now = func() time.Time { return clock }

	key := "1.2.3.4"
	for i := 0; i < 3; i++ {
		if !r.Allow(key) {
			t.Fatalf("attempt %d should be allowed", i)
		}
		r.Fail(key)
	}
	if r.Allow(key) {
		t.Error("4th attempt should be blocked")
	}
	if ra := r.RetryAfter(key); ra <= 0 || ra > 5*time.Minute {
		t.Errorf("RetryAfter = %v", ra)
	}

	// Window slides → allowed again.
	clock = base.Add(6 * time.Minute)
	if !r.Allow(key) {
		t.Error("attempt after window should be allowed")
	}

	// Reset clears failures.
	clock = base
	r.Fail(key)
	r.Fail(key)
	r.Reset(key)
	if !r.Allow(key) {
		t.Error("after reset should be allowed")
	}
}

func TestRateLimiterAttemptCountsBeforeVerify(t *testing.T) {
	// The check and the record are one step, so a burst of parallel logins
	// cannot all pass the check before any of them is counted.
	r := NewRateLimiter(3, 5*time.Minute)
	passed := 0
	for i := 0; i < 50; i++ {
		if r.Attempt("10.0.0.9") {
			passed++
		}
	}
	if passed != 3 {
		t.Errorf("%d attempts passed, want 3", passed)
	}
	if r.RetryAfter("10.0.0.9") <= 0 {
		t.Error("blocked key should report a retry delay")
	}
}

func TestRateLimiterGlobalBudget(t *testing.T) {
	// Rotating the client address must not buy unlimited guesses.
	r := NewRateLimiter(3, 5*time.Minute) // global budget = 30
	passed := 0
	for i := 0; i < 500; i++ {
		if r.Attempt(string(rune('a'+i%26)) + string(rune('a'+i/26))) {
			passed++
		}
	}
	if passed != 30 {
		t.Errorf("%d attempts passed across keys, want 30", passed)
	}
	if r.Attempt("fresh-key") {
		t.Error("a fresh key must be refused once the global budget is spent")
	}
}

func TestRateLimiterSweepsIdleKeys(t *testing.T) {
	clock := time.Now()
	r := NewRateLimiter(3, time.Minute)
	r.now = func() time.Time { return clock }
	for i := 0; i < 20; i++ {
		r.Attempt(string(rune('a' + i)))
	}
	clock = clock.Add(3 * time.Minute)
	r.Attempt("later")
	if n := len(r.attempts); n != 1 {
		t.Errorf("%d keys tracked after the window passed, want 1", n)
	}
}

func TestVerifyRejectsOversizedParams(t *testing.T) {
	// A hash demanding 4 GiB must be refused, not computed.
	huge := "$argon2id$v=19$m=4194304,t=3,p=2$c2FsdHNhbHRzYWx0c2FsdA$" +
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := VerifyPassword("x", huge); err == nil {
		t.Error("expected oversized argon2 parameters to be rejected")
	}
}
