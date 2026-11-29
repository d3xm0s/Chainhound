package intel

import (
	"testing"
	"time"
)

func TestFactCacheExpiry(t *testing.T) {
	clock := useClock(t)
	c := newFactCache()

	known := &facts{}
	known.name("Binance 14", weightPublic, srcBlockscout, "")
	c.put("pos", known)
	c.put("neg", nil)
	c.put("neg-empty", &facts{})

	if f, ok := c.get("pos"); !ok || f == nil {
		t.Fatal("positive entry must be served")
	}
	for _, k := range []string{"neg", "neg-empty"} {
		if f, ok := c.get(k); !ok || f != nil {
			t.Fatalf("%s: a clean miss must be remembered as a hit without facts", k)
		}
	}
	if _, ok := c.get("never-asked"); ok {
		t.Fatal("unknown key must miss")
	}

	clock.advance(negativeTTL - time.Minute)
	if _, ok := c.get("neg"); !ok {
		t.Error("negative entry expired before its TTL")
	}
	clock.advance(2 * time.Minute)
	if _, ok := c.get("neg"); ok {
		t.Error("negative entry outlived its 30 minute TTL")
	}
	if _, ok := c.get("pos"); !ok {
		t.Error("positive entry must outlive negative ones")
	}

	clock.advance(positiveTTL - negativeTTL - 2*time.Minute)
	if _, ok := c.get("pos"); !ok {
		t.Error("positive entry expired before its TTL")
	}
	clock.advance(2 * time.Minute)
	if _, ok := c.get("pos"); ok {
		t.Error("positive entry outlived its 6 hour TTL")
	}
}

func TestBreakerPause(t *testing.T) {
	clock := useClock(t)
	b := newBreaker()
	if _, down := b.blocked("goplus"); down {
		t.Fatal("fresh breaker must be closed")
	}
	b.trip("goplus", "http 503")
	if reason, down := b.blocked("goplus"); !down || reason != "http 503" {
		t.Fatalf("tripped breaker = %q, %v", reason, down)
	}
	if _, down := b.blocked("blockscout"); down {
		t.Error("one failing source must not block another")
	}
	clock.advance(breakerPause + time.Second)
	if _, down := b.blocked("goplus"); down {
		t.Error("breaker must close again after the pause")
	}
}
