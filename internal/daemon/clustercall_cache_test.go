package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// The stale-read cache holds at most readCacheSize answers and readCacheBytes of bodies
// per worker, dropping the oldest first, and never drops the answer just put.
func TestReadCacheIsBoundedBySizeAndCount(t *testing.T) {
	var c readCache
	t0 := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	big := json.RawMessage(`"` + string(bytes.Repeat([]byte("x"), 1<<20)) + `"`)
	for i := 0; i < 40; i++ {
		c.put("w", fmt.Sprintf("k%d", i), cachedRead{status: 200, body: big, at: t0.Add(time.Duration(i) * time.Second)})
	}
	size, n := 0, 0
	for _, e := range c.by["w"] {
		size += len(e.body)
		n++
	}
	if size > readCacheBytes {
		t.Fatalf("one worker's answers hold %d bytes, over %d", size, readCacheBytes)
	}
	if _, ok := c.get("w", "k39"); !ok {
		t.Fatal("the newest answer was dropped")
	}
	if _, ok := c.get("w", "k0"); ok {
		t.Fatal("the oldest answer was kept past the byte cap")
	}
	if n < 2 {
		t.Fatalf("only %d answers kept", n)
	}

	small := json.RawMessage(`[]`)
	for i := 0; i < readCacheSize+50; i++ {
		c.put("s", fmt.Sprintf("k%d", i), cachedRead{status: 200, body: small, at: t0.Add(time.Duration(i) * time.Second)})
	}
	if got := len(c.by["s"]); got != readCacheSize {
		t.Fatalf("%d answers kept, want %d", got, readCacheSize)
	}
	if _, ok := c.get("s", "k0"); ok {
		t.Fatal("the oldest answer was kept past the count cap")
	}

	huge := json.RawMessage(bytes.Repeat([]byte("1"), readCacheBytes+1))
	c.put("h", "k", cachedRead{status: 200, body: huge, at: t0})
	if _, ok := c.get("h", "k"); ok {
		t.Fatal("an answer over the whole cap was kept")
	}
}
