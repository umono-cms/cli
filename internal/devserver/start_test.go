package devserver

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain runs the test binary as a fake Umono when UMONO_DEVSERVER_FAKE is
// not empty: it runs the mode it names. The mode "answer" listens on
// 127.0.0.1:$PORT and answers every request with $UMONO_THEME_DEV, a
// newline and its working directory. Every other mode listens on
// 127.0.0.1:$PORT too and prints "listening on $PORT" to stderr before it
// does anything else: "exit" exits with an error instead of an answer,
// "late" answers after the file "answer" shows up in its working directory,
// "redirect" redirects every request and "silent" never answers.
func TestMain(m *testing.M) {
	mode := os.Getenv("UMONO_DEVSERVER_FAKE")
	if mode != "" {
		runFake(mode)
	}
	os.Exit(m.Run())
}

// runFake runs the fake Umono of the given mode.
func runFake(mode string) {
	// A failed test does not stop the fake: it does not outlive the tests for long.
	time.AfterFunc(time.Minute, func() { os.Exit(1) })
	port := os.Getenv("PORT")
	wd, _ := os.Getwd()

	switch mode {
	case "answer":
		body := os.Getenv("UMONO_THEME_DEV") + "\n" + wd
		err := http.ListenAndServe("127.0.0.1:"+port, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, body)
		}))
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "listening on "+port)

	switch mode {
	case "exit":
		conn, err := listener.Accept()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		conn.Close()
		fmt.Fprintln(os.Stderr, "startup failed")
		os.Exit(1)
	case "late":
		http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeFile(filepath.Join(wd, "requested"))
			for {
				if _, err := os.Stat(filepath.Join(wd, "answer")); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			w.WriteHeader(http.StatusInternalServerError)
		}))
	case "redirect":
		http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusFound)
		}))
	case "silent":
		http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {}
		}))
	default:
		fmt.Fprintln(os.Stderr, "unknown mode "+mode)
		os.Exit(1)
	}
}

// writeFile writes an empty file at path.
func writeFile(path string) {
	os.WriteFile(path, nil, 0o644)
}

// writeFakeBinary writes Dir(project)/umono as a script that runs the test
// binary as a fake Umono of the given mode.
func writeFakeBinary(t *testing.T, project, mode string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("skipping on windows")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := Dir(project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", dir, err)
	}
	path := filepath.Join(dir, "umono")
	content := "#!/bin/sh\nUMONO_DEVSERVER_FAKE='" + mode + "' exec '" + exe + "'\n"
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestStartRunsTheServerInDevMode(t *testing.T) {
	project := t.TempDir()
	writeFakeBinary(t, project, "answer")

	s, err := Start(project)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	})

	resp, err := http.Get(s.URL)
	if err != nil {
		t.Fatalf("http.Get(%s): %v", s.URL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	got := string(body)
	want := project + "\n" + Dir(project)
	if got != want {
		parts := strings.SplitN(got, "\n", 2)
		wantParts := strings.SplitN(want, "\n", 2)
		if len(parts) == 2 && len(wantParts) == 2 {
			match := true
			for i := range parts {
				g, errG := filepath.EvalSymlinks(parts[i])
				w, errW := filepath.EvalSymlinks(wantParts[i])
				if errG != nil || errW != nil || g != w {
					match = false
					break
				}
			}
			if !match {
				t.Fatalf("body = %q, want %q", got, want)
			}
		} else {
			t.Fatalf("body = %q, want %q", got, want)
		}
	}

	if err := s.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := http.Get(s.URL); err == nil {
		t.Fatalf("http.Get(%s) after Stop: nil error, want non-nil", s.URL)
	}
}

func TestStartFailsWhenTheServerExits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping on windows")
	}
	project := t.TempDir()
	dir := Dir(project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", dir, err)
	}
	path := filepath.Join(dir, "umono")
	content := "#!/bin/sh\necho broken >&2\nexit 1\n"
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}

	_, err := Start(project)
	if err == nil {
		t.Fatalf("Start returned nil error, want non-nil")
	}
	if !strings.Contains(err.Error(), "broken") {
		t.Fatalf("err = %v, want it to contain %q", err, "broken")
	}
}

func TestStartFailsWhenTheServerExitsAfterListening(t *testing.T) {
	project := t.TempDir()
	writeFakeBinary(t, project, "exit")

	_, err := Start(project)
	if err == nil {
		t.Fatalf("Start returned nil error, want non-nil")
	}
	if !strings.Contains(err.Error(), "exited") {
		t.Fatalf("err = %v, want it to contain %q", err, "exited")
	}
	if !strings.Contains(err.Error(), "startup failed") {
		t.Fatalf("err = %v, want it to contain %q", err, "startup failed")
	}
}

func TestStartWaitsForTheAnswer(t *testing.T) {
	project := t.TempDir()
	writeFakeBinary(t, project, "late")

	type result struct {
		server *Server
		err    error
	}
	results := make(chan result, 1)
	go func() {
		s, err := start(project, 20*time.Second)
		results <- result{s, err}
	}()

	requested := filepath.Join(Dir(project), "requested")
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(requested); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the file %s did not show up within 20s", requested)
		}
		time.Sleep(10 * time.Millisecond)
	}

	select {
	case res := <-results:
		t.Fatalf("start returned before the answer: err = %v", res.err)
	case <-time.After(300 * time.Millisecond):
	}

	if err := os.WriteFile(filepath.Join(Dir(project), "answer"), nil, 0o644); err != nil {
		t.Fatalf("write answer: %v", err)
	}

	select {
	case res := <-results:
		if res.err != nil {
			t.Fatalf("start: %v", res.err)
		}
		if res.server != nil {
			defer res.server.Stop()
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("start did not return within 20s")
	}
}

func TestStartTakesARedirectAsAnAnswer(t *testing.T) {
	project := t.TempDir()
	writeFakeBinary(t, project, "redirect")

	s, err := start(project, 10*time.Second)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := s.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestStartFailsWhenTheServerNeverAnswers(t *testing.T) {
	project := t.TempDir()
	writeFakeBinary(t, project, "silent")

	_, err := start(project, 2*time.Second)
	if err == nil {
		t.Fatalf("start returned nil error, want non-nil")
	}
	if !strings.Contains(err.Error(), "did not answer within 2s") {
		t.Fatalf("err = %v, want it to contain %q", err, "did not answer within 2s")
	}
	if !strings.Contains(err.Error(), "listening on ") {
		t.Fatalf("err = %v, want it to contain %q", err, "listening on ")
	}

	port := portAfter(err.Error(), "listening on ")
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 2*time.Second)
	if err == nil {
		conn.Close()
		t.Fatalf("net.DialTimeout 127.0.0.1:%s: nil error, want non-nil", port)
	}
}

// portAfter returns the port that follows marker in s.
func portAfter(s, marker string) string {
	i := strings.Index(s, marker)
	if i < 0 {
		return ""
	}
	rest := s[i+len(marker):]
	j := strings.IndexAny(rest, " \n\r")
	if j < 0 {
		return rest
	}
	return rest[:j]
}
