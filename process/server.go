package process

import (
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"pkg.termer.net/kwyte"
	"pkg.termer.net/kwyte/internal/control"
)

// server is a process that runs an app. Those of Config.Main have no conn.
type server struct {
	cmd     *exec.Cmd
	program os.FileInfo
	conn    net.Conn
	replies chan control.Reply // closed when the connection ends
	token   string
	rules   string // path
	addr    string // of the app
	proxy   *httputil.ReverseProxy
	idle    func()
	exited  chan struct{}
	output  tail
}

func (s *server) problem() string {
	text := "the server stopped: " + s.cmd.ProcessState.String()
	if out := strings.TrimSpace(s.output.String()); out != "" {
		text += "\n" + out
	}
	return text
}

// exitError returns the output of a server that stopped, which already is in the log.
func (s *server) exitError() error { return kwyte.Logged{Err: kwyte.Errors{s.problem()}} }

// runs reports whether this is a process of what is in the file of a program now.
func (s *server) runs(program string) bool {
	// If nothing changed, go build only changes the time of the file. Otherwise it creates
	// another one, because this one is in use.
	info, err := os.Stat(program)
	return err == nil && os.SameFile(s.program, info) && s.program.Size() == info.Size()
}

func (e *Env) start(program string, settings control.Settings, args, env []string) (*server, error) {
	info, err := os.Stat(program)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	s := &server{cmd: exec.Command(program, args...), program: info, exited: make(chan struct{}), replies: make(chan control.Reply)}
	s.cmd.Dir = e.host.Dir()
	s.cmd.Env = slices.Concat(os.Environ(), e.cfg.Env, env, []string{control.Variable + "=" + string(data)})
	s.cmd.Stdout = os.Stdout
	s.cmd.Stderr = io.MultiWriter(os.Stderr, &s.output)
	s.cmd.WaitDelay = time.Second
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		s.cmd.Wait()
		close(s.exited)
	}()
	return s, nil
}

// listenTime is how long a program of Config.Main gets until it listens.
const listenTime = 30 * time.Second

// startMain starts a program of Config.Main, and waits until it listens.
func (e *Env) startMain(ctx context.Context, program string, manifest []byte) (*server, error) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := free.Addr().(*net.TCPAddr)
	free.Close()
	port := strconv.Itoa(addr.Port)
	replace := strings.NewReplacer("{port}", port, "{addr}", "localhost:"+port)
	var args []string
	for _, a := range e.cfg.Args {
		args = append(args, replace.Replace(a))
	}
	s, err := e.start(program, control.Settings{Manifest: manifest}, args, []string{"PORT=" + port})
	if err != nil {
		return nil, err
	}
	s.rules = e.host.Root() + control.StylesPath
	limit := time.After(listenTime)
	for {
		// It may listen on only one of them.
		for _, host := range []string{"127.0.0.1", "[::1]"} {
			if conn, err := net.DialTimeout("tcp", host+":"+port, time.Second); err == nil {
				conn.Close()
				s.addr = host + ":" + port
				return s, nil
			}
		}
		select {
		case <-s.exited:
			return nil, s.exitError()
		case <-ctx.Done():
			s.stop()
			return nil, ctx.Err()
		case <-limit:
			s.stop()
			return nil, fmt.Errorf("the server does not listen on the port in the environment variable PORT, which was %s; use it, or Config.Args", port)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// startApp starts a program of a Runner, and waits until it is ready to open the app.
func (e *Env) startApp(ctx context.Context, program string) (*server, control.Reply, error) {
	var none control.Reply
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, none, err
	}
	defer listener.Close()
	token := rand.Text()
	s, err := e.start(program, control.Settings{Control: listener.Addr().String(), Token: token}, nil, nil)
	if err != nil {
		return nil, none, err
	}
	s.token, s.rules = token, "/"+control.StylesPath
	type connection struct {
		net.Conn
		replies *jsontext.Decoder
		first   control.Reply
	}
	ready := make(chan connection)
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				c := connection{Conn: conn, replies: jsontext.NewDecoder(conn)}
				if json.UnmarshalDecode(c.replies, &c.first) == nil && c.first.Token == token {
					select {
					case ready <- c:
						return
					case <-finished:
					}
				}
				conn.Close()
			}()
		}
	}()
	select {
	case <-ctx.Done():
		s.stop()
		return nil, none, ctx.Err()
	case <-s.exited:
		return nil, none, s.exitError()
	case c := <-ready:
		s.conn = c.Conn
		go func() {
			defer close(s.replies)
			for {
				var r control.Reply
				if json.UnmarshalDecode(c.replies, &r) != nil {
					return
				}
				select {
				case s.replies <- r:
				case <-s.exited:
					return
				}
			}
		}()
		return s, c.first, nil
	}
}

// send sends a command, and waits for the reply. After an error, the server cannot be
// used, except for requests.
func (s *server) send(ctx context.Context, c control.Command) (control.Reply, error) {
	var none control.Reply
	if err := json.MarshalWrite(s.conn, c); err != nil {
		return none, s.wait(ctx, err)
	}
	select {
	case r, ok := <-s.replies:
		if !ok {
			return none, s.wait(ctx, errors.New("the server closed its connection"))
		}
		return r, nil
	case <-ctx.Done():
		return none, ctx.Err()
	}
}

// wait returns the output of the server if it stops soon, or err.
func (s *server) wait(ctx context.Context, err error) error {
	select {
	case <-s.exited:
		return s.exitError()
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
		return err
	}
}

// Rules implements kwyte.Program.
func (s *server) Rules(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.addr+s.rules, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Token", s.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK || !jsontext.Value(data).IsValid() {
		return nil, err // the app does not have package assets
	}
	return data, nil
}

// stop stops the process, and waits for that.
func (s *server) stop() {
	switch {
	case s.proxy == nil:
		s.cmd.Process.Kill() // the app is not open, or not completely
	case s.conn == nil:
		if s.cmd.Process.Signal(os.Interrupt) != nil { // Windows does not have it
			s.cmd.Process.Kill()
		}
	default:
		s.conn.Close()
	}
	select {
	case <-s.exited:
	case <-time.After(3 * time.Second):
		s.cmd.Process.Kill()
		<-s.exited
	}
	if s.conn != nil {
		s.conn.Close()
	}
	if s.idle != nil {
		s.idle()
	}
}

// tail keeps the end of what is written to it.
type tail struct {
	mu   sync.Mutex
	data []byte
}

const maxTail = 4000

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, b...)
	if len(t.data) > 2*maxTail {
		t.data = slices.Clone(t.data[len(t.data)-maxTail:])
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data[max(0, len(t.data)-maxTail):])
}
