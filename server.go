package kwyte

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pkg.termer.net/kwyte/assets"
)

// Server is a development server. Run must be called for it to answer.
type Server struct {
	cfg     Config
	watch   *watcher
	members []*member
	handler http.Handler
	eval    atomic.Bool
	started chan struct{} // closed when the handler exists

	mu      sync.Mutex
	changed chan struct{} // closed when pages may need something
	seq     int           // of the last change
}

// member is an environment of a Server. The fields after wake need its mutex.
type member struct {
	env  Environment
	host *Host
	wake chan struct{}

	pending   map[string]File // since the last Update that succeeded, by path
	first     bool            // no Update has succeeded
	dirty     bool            // something is new since Update was called
	running   bool
	cancel    context.CancelFunc
	described bool // see Describer
	failed    bool // the last Update
	errs      []string
	reported  []string
}

// ok reports whether the environment matches the source code.
func (m *member) ok() bool {
	return !m.dirty && !m.running && !m.failed && len(m.reported) == 0
}

// NewServer returns a development server.
func NewServer(cfg Config) (*Server, error) {
	cfg.Environments = slices.Clone(cfg.Environments)
	if err := cfg.check(); err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, watch: newWatcher(cfg.Dir), changed: make(chan struct{}), started: make(chan struct{})}
	for _, e := range cfg.Environments {
		m := &member{env: e, wake: make(chan struct{}, 1), pending: map[string]File{}, first: true, dirty: true}
		m.host = &Host{cfg: &s.cfg, name: e.Name(), server: s, member: m}
		s.members = append(s.members, m)
	}
	return s, nil
}

// notify makes everything that waits look again.
func (s *Server) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.changed)
	s.changed = make(chan struct{})
}

// watchInterval is how often to look for changes. If that takes long, it happens less
// often, so that it never needs much more than 5% of a CPU core.
const watchInterval = 50 * time.Millisecond

// Run runs the app until ctx is canceled. It returns an error if an environment cannot
// start.
func (s *Server) Run(ctx context.Context) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var err error
	begun := s.members[:0:0]
	for _, m := range s.members {
		if e, ok := m.env.(Starter); ok {
			if err = e.Start(ctx, m.host); err != nil {
				err = fmt.Errorf("%s: %w", m.env.Name(), err)
				break
			}
		}
		begun = append(begun, m)
	}
	var working sync.WaitGroup
	if err == nil {
		s.handler = s.pages(s.chain())
		close(s.started)
		s.scan(true)
		for _, m := range s.members {
			working.Go(func() { s.work(ctx, m) })
		}
		for ctx.Err() == nil {
			start := time.Now()
			s.scan(false)
			select {
			case <-ctx.Done():
			case <-time.After(max(watchInterval, 20*time.Since(start))):
			}
		}
	}
	stop()
	working.Wait()
	for _, m := range slices.Backward(begun) {
		if c, ok := m.env.(io.Closer); ok {
			err = errors.Join(err, c.Close())
		}
	}
	return err
}

// scan looks for changes, and gives them to the environments.
func (s *Server) scan(first bool) {
	files := s.watch.scan()
	if len(files) == 0 && !first {
		return
	}
	s.mu.Lock()
	s.seq++
	for i := range files {
		files[i].seq = s.seq
	}
	s.mu.Unlock()
	rest := files
	for _, m := range s.members {
		if c, ok := m.env.(Claimer); ok {
			rest = c.Claim(Change{First: first, Files: rest})
		}
	}
	if first {
		rest = files
	}
	s.mu.Lock()
	for _, m := range s.members {
		see := rest
		again := false // the change may fix something
		if m.failed && !m.dirty || len(m.reported) > 0 {
			see, again = files, true
		}
		f, filters := m.env.(Filter)
		for _, file := range see {
			if !filters || f.Uses(file) {
				m.pending[file.Path] = file
				again = true
			}
		}
		if again || first {
			m.dirty, m.described = true, false
			if m.cancel != nil {
				m.cancel()
			}
			select {
			case m.wake <- struct{}{}:
			default:
			}
		}
	}
	s.mu.Unlock()
	s.settle()
}

// work calls Update of an environment when that is needed.
func (s *Server) work(ctx context.Context, m *member) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		}
		s.mu.Lock()
		attempt, cancel := context.WithCancel(ctx)
		m.dirty, m.running, m.cancel = false, true, cancel
		c := Change{First: m.first, Files: slices.SortedFunc(maps.Values(m.pending), func(a, b File) int { return strings.Compare(a.Path, b.Path) })}
		s.mu.Unlock()

		err := m.env.Update(attempt, c)
		canceled := attempt.Err() != nil
		cancel()

		s.mu.Lock()
		m.running, m.cancel = false, nil
		news := false
		if !canceled {
			errs := list(err)
			_, logged := errors.AsType[Logged](err)
			news = !logged && len(errs) > 0 && !slices.Equal(errs, m.errs)
			m.failed, m.errs, m.described = err != nil, errs, true
			if err == nil {
				m.first = false
				for _, f := range c.Files {
					if m.pending[f.Path].seq == f.seq {
						delete(m.pending, f.Path)
					}
				}
			}
		}
		s.mu.Unlock()
		if news {
			m.host.Logf("%s", err)
		}
		s.settle()
	}
}

// settle commits what waited, if everything is up to date, and tells pages.
func (s *Server) settle() {
	s.mu.Lock()
	ready := !slices.ContainsFunc(s.members, func(m *member) bool { return !m.ok() })
	s.mu.Unlock()
	if ready {
		for _, m := range s.members {
			if c, ok := m.env.(Committer); ok {
				c.Commit()
			}
		}
	}
	s.notify()
}

// describe completes a manifest. If there is an error, old says whether the manifest has at
// least what environments had before. See Host.Manifest.
func (s *Server) describe(ctx context.Context, manifest *assets.Manifest) (old bool, err error) {
	old = true
	for _, m := range s.members {
		d, ok := m.env.(Describer)
		if !ok {
			continue
		}
		for {
			s.mu.Lock()
			described, failed, first, changed := m.described, m.failed && !m.running && !m.dirty, m.first, s.changed
			s.mu.Unlock()
			if failed {
				err = ErrWaiting
				old = old && !first
				break
			}
			if described {
				break
			}
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-changed:
			}
		}
		d.Describe(manifest)
	}
	return old, err
}

// errors returns the current problems of all environments.
func (s *Server) errors() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, m := range s.members {
		for _, e := range slices.Concat(m.errs, m.reported) {
			if !slices.Contains(out, e) { // several compilers find the same mistakes
				out = append(out, e)
			}
		}
	}
	return out
}

// states returns the states that pages start with.
func (s *Server) states() string {
	v := url.Values{}
	for _, m := range s.members {
		if f, ok := m.env.(Follower); ok {
			if state := f.State(); state != "" {
				v.Set(m.env.Name(), state)
			}
		}
	}
	return v.Encode()
}

// chain returns the handler of all environments.
func (s *Server) chain() http.Handler {
	var h http.Handler = http.NotFoundHandler()
	for _, m := range slices.Backward(s.members) {
		if e, ok := m.env.(Handler); ok {
			h = e.Handler(h)
		}
	}
	return h
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case <-s.started:
		s.handler.ServeHTTP(w, r)
	case <-r.Context().Done():
	}
}
