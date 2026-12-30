package window

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestMessagesArriveInOrder(t *testing.T) {
	r, w := io.Pipe()
	app, win := NewConn(strings.NewReader(""), w), NewConn(r, io.Discard)
	folder := ""
	sent := []Message{{Open: "http://127.0.0.1:1/?key=a&b=\"c\""}, {Pick: "Add a project"}, {Error: "two\nlines"}, {Folder: &folder}}
	go func() {
		for _, m := range sent {
			_ = app.Send(m)
		}
		_ = w.Close()
	}()
	for i, want := range sent {
		got, err := win.Receive()
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if got.Open != want.Open || got.Pick != want.Pick || got.Error != want.Error || (got.Folder == nil) != (want.Folder == nil) {
			t.Errorf("message %d = %+v, want %+v", i, got, want)
		}
	}
	if _, err := win.Receive(); !errors.Is(err, io.EOF) {
		t.Errorf("after the end: %v, want io.EOF", err)
	}
}

func TestReceiveRefusesOtherText(t *testing.T) {
	if _, err := NewConn(strings.NewReader("hello\n"), io.Discard).Receive(); err == nil || errors.Is(err, io.EOF) {
		t.Errorf("Receive = %v, want an error that says so", err)
	}
}
