package activity

import (
	"strings"
	"testing"
	"time"
)

func TestLog(t *testing.T) {
	l := New(3, 1)
	ch, cancel := l.Subscribe()
	defer cancel()
	l.Add(Event{Tool: "a", Result: strings.Repeat("x", 1000)}, []byte("img1"))
	l.Add(Event{Tool: "b"}, []byte("img2"))
	l.Add(Event{Tool: "c"}, nil)
	l.Add(Event{Tool: "d"}, nil)
	r := l.Recent(0)
	if len(r) != 3 || r[0].Tool != "b" || r[2].Tool != "d" {
		t.Fatalf("recent: %+v", r)
	}
	if l.Image(1) != nil || string(l.Image(2)) != "img2" || !r[0].HasImage {
		t.Fatal("only the last picture is kept")
	}
	select {
	case e := <-ch:
		if e.Tool != "a" || len(e.Result) > 410 {
			t.Fatalf("first event: %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
}
