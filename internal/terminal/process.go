package terminal

// process abstracts the platform-specific shell transport. Unix uses a real
// PTY; Windows uses stdin/stdout pipes because creack/pty cannot allocate a
// pseudo-terminal there.
type process interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Resize(cols, rows uint16) error
	Signal() error
	Wait() error
	ExitCode() int
	// Finish unblocks the reader goroutine after Wait has returned and does not
	// return until the reader has stopped.
	Finish(readDone <-chan struct{})
	Close() error
}
