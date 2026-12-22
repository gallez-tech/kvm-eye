package activity

import (
	"testing"
	"time"
)

func TestLog(t *testing.T) {
	l := New(3, 1)
	ch, cancel := l.Subscribe()
	defer cancel()
	l.Add(Event{Tool: "a"}, []byte("img1"))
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
		if e.Tool != "a" {
			t.Fatalf("first event: %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
}

func TestMetadataOnly(t *testing.T) {
	l := New(2, 0)
	ch, cancel := l.Subscribe()
	defer cancel()
	id := l.Add(Event{Tool: "display_snapshot", HasImage: true}, []byte("private image"))
	if (<-ch).HasImage || l.Image(id) != nil || l.Recent(1)[0].HasImage {
		t.Fatal("images disabled but screenshot retained")
	}
}

func TestImageRemovedWithEvent(t *testing.T) {
	l := New(1, 60)
	id := l.Add(Event{Tool: "display_snapshot"}, []byte("private image"))
	l.Add(Event{Tool: "display_status"}, nil)
	if l.Image(id) != nil || l.imageBytes != 0 {
		t.Fatal("image outlived event")
	}
}
