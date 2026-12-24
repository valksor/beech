package launch

import (
	"bytes"
	"os"
	"testing"
	"time"
)

// slow is a reader of the copy that takes longer over its first part than the rest of the pipe is waited for.
type slow struct {
	bytes.Buffer
	delay time.Duration
}

func (s *slow) Write(data []byte) (int, error) {
	time.Sleep(s.delay)
	s.delay = 0
	return s.Buffer.Write(data)
}

func TestTheRestOfStandardError(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// The write end stays open, as with a process that the program left.
	defer func() {
		if err := write.Close(); err != nil {
			t.Error(err)
		}
	}()
	const limit, size = 200 * time.Millisecond, 200_000
	wrote := make(chan error, 1)
	go func() {
		_, err := write.Write(bytes.Repeat([]byte("x"), size))
		wrote <- err
	}()
	out := &slow{delay: limit + limit/4}
	if err := passStderr(read, &watch{}, out, limit)(); err != nil {
		t.Fatal(err)
	}
	if out.Len() != size {
		t.Fatalf("%d of %d bytes", out.Len(), size)
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
}
