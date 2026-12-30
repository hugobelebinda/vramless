package app

import "io"

// WindowOptions are what the window needs; Windows uses only ProfileDir.
type WindowOptions struct {
	ProfileDir string             // Windows: the window's own profile, ~/.vramless/app-window
	Program    string             // macOS and Linux: the path of vramless-window
	CLI        string             // the path of this program, for the Dock or the applications menu
	Home       string             // the person's home folder
	Pipe       io.ReadWriteCloser // set when the window started the app, and waits for the page
}

// NewWindow returns the app's window; Open shows it.
func NewWindow(o WindowOptions) *Window { return &Window{o: o} }
