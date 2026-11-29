package daemon

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// A handler behind swapWriter that flushes (a stream) answers at once, with its sentinels
// swapped back, rather than waiting for the handler to end; one that does not is held and
// swapped whole.
func TestSwapWriterStreams(t *testing.T) {
	sw := &swaps{}
	sent := sw.add(42)
	if sent != strconv.FormatInt(sentinelBase, 10) {
		t.Fatalf("first sentinel %s", sent)
	}

	rec := httptest.NewRecorder()
	w := &swapWriter{ResponseWriter: rec, sw: sw, code: http.StatusOK}
	w.WriteHeader(http.StatusAccepted)
	w.Write([]byte("data: " + sent + "\n\n"))
	if err := http.NewResponseController(w).Flush(); err != nil {
		t.Fatalf("flush through the controller: %v", err)
	}
	if !rec.Flushed || rec.Code != http.StatusAccepted || rec.Body.String() != "data: 42\n\n" {
		t.Fatalf("after flush: flushed=%v code=%d body=%q", rec.Flushed, rec.Code, rec.Body.String())
	}
	w.Write([]byte("data: again " + sent + "\n\n"))
	if got := rec.Body.String(); got != "data: 42\n\ndata: again 42\n\n" {
		t.Fatalf("a write after the flush is not passed through swapped: %q", got)
	}
	w.flush()
	if got := rec.Body.String(); got != "data: 42\n\ndata: again 42\n\n" {
		t.Fatalf("the end of a stream wrote again: %q", got)
	}

	held := httptest.NewRecorder()
	w = &swapWriter{ResponseWriter: held, sw: sw, code: http.StatusOK}
	w.Header().Set("Content-Length", "99")
	w.Write([]byte(`{"id":` + sent + `}`))
	if held.Body.Len() != 0 {
		t.Fatalf("an answer that does not flush was sent before the handler ended: %q", held.Body.String())
	}
	w.flush()
	if held.Body.String() != `{"id":42}` || held.Header().Get("Content-Length") != "" {
		t.Fatalf("held answer: %q, Content-Length %q", held.Body.String(), held.Header().Get("Content-Length"))
	}
}
