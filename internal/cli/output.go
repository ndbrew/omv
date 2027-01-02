package cli

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// output protects command output and progress, never interactive prompts.
// Pass terminals and files through unchanged. For a pipe, give os/exec a
// writer so it copies the output instead of handing msb the reader's pipe.
// msb can panic if that reader exits early (for example, grep -q).
func output(w io.Writer) io.Writer {
	f, ok := w.(*os.File)
	if !ok {
		return w
	}
	info, err := f.Stat()
	if err != nil || info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return f
	}
	return pipeWriter{f, info}
}

// With 2>&1, give os/exec the same writer for both streams. It then uses
// one pipe and preserves the order of msb's writes.
func listOutputs(out, errOut io.Writer) (io.Writer, io.Writer) {
	out, errOut = output(out), output(errOut)
	stdout, outPipe := out.(pipeWriter)
	stderr, errPipe := errOut.(pipeWriter)
	if outPipe && errPipe && os.SameFile(stdout.info, stderr.info) {
		return out, out
	}
	return out, errOut
}

type pipeWriter struct {
	file *os.File
	info os.FileInfo
}

func (w pipeWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	if errors.Is(err, syscall.EPIPE) {
		// Keep draining the child so it can finish and report its exit status.
		return len(p), nil
	}
	return n, err
}
