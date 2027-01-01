package controlplane

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/cdalar/onctl/pkg/run"
)

// Dial opens the status stream of the box named name (run.StatusPort):
// run.StatusScript's output, again whenever it changes, each ended by a
// run.StatusFrameEnd line.
type Dial func(ctx context.Context, name string) (net.Conn, error)

// streamQuiet is how long a stream may say nothing before it counts as
// dead: the box says everything again every 15 seconds.
const streamQuiet = time.Minute

// Streams keeps one status stream per box, opened from this side, and
// what each box said last. A box whose stream can't be opened or has
// ended has nothing here, and is asked over ssh as before.
type Streams struct {
	Dial Dial
	// Changed is called when a box says something it hadn't; nil for
	// nobody to tell.
	Changed func()

	mu    sync.Mutex
	boxes map[string]*string // nil: connecting, nothing heard yet
}

// Latest is what the box named name said last. Without a stream to it
// one is opened, in the background, and ok is false until it has spoken.
func (s *Streams) Latest(name string) (raw string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if said, following := s.boxes[name]; following {
		if said == nil {
			return "", false
		}
		return *said, true
	}
	if s.boxes == nil {
		s.boxes = map[string]*string{}
	}
	s.boxes[name] = nil
	go s.follow(name)
	return "", false
}

// follow reads the box's stream until it ends, then forgets the box: the
// next Latest tries again.
func (s *Streams) follow(name string) {
	defer func() {
		s.mu.Lock()
		delete(s.boxes, name)
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, err := s.Dial(ctx, name)
	cancel()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	lines := bufio.NewScanner(conn)
	lines.Buffer(nil, 1<<20)
	var frame []string
	for {
		_ = conn.SetReadDeadline(time.Now().Add(streamQuiet))
		if !lines.Scan() {
			return
		}
		if line := lines.Text(); line != run.StatusFrameEnd {
			frame = append(frame, line)
			continue
		}
		raw := strings.Join(frame, "\n")
		frame = nil
		s.mu.Lock()
		was := s.boxes[name]
		s.boxes[name] = &raw
		s.mu.Unlock()
		if (was == nil || *was != raw) && s.Changed != nil {
			s.Changed()
		}
	}
}
