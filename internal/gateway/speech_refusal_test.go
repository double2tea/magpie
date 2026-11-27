package gateway

import (
	"io"
	"net/http"
	"testing"
	"time"
)

func TestSpeechChunkedJSONAudioStartsBeforeClipEnds(t *testing.T) {
	in, out := io.Pipe()
	defer in.Close()
	defer out.Close()
	ready := make(chan []byte, 1)
	start := `{"id":"clip", "audio_data":"`
	go func() {
		res := &http.Response{Header: http.Header{"Content-Type": {"application/json"}}, Body: in, ContentLength: -1}
		speechRefusal(res)
		b := make([]byte, len(start))
		io.ReadFull(res.Body, b)
		ready <- b
	}()
	for _, part := range []string{start[:1], start[1:]} {
		io.WriteString(out, part)
	}
	select {
	case got := <-ready:
		if string(got) != start {
			t.Fatalf("audio prefix %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("waited for the rest of the JSON audio")
	}
}
