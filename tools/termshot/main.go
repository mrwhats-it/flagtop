// Command termshot runs a program in a real pseudo-terminal of a fixed size,
// types a key script, and prints the final screen as plain text. flagtop
// uses it for end-to-end checks and README screenshots.
//
//	go run ./tools/termshot -w 120 -h 32 -keys 'w1500,j,j,space,w300' -- ./flagtop --demo
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
)

func main() {
	w := flag.Int("w", 120, "columns")
	h := flag.Int("h", 32, "rows")
	script := flag.String("keys", "w1500", "comma-separated: wNNN (wait ms), enter, esc, space, tab, up, down, ctrl+c, or literal text")
	raw := flag.String("raw", "", "also write the raw byte stream here")
	ansi := flag.Bool("ansi", false, "print the screen with colors (ANSI)")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: termshot [flags] -- command [args]")
		os.Exit(2)
	}
	cmd := exec.Command(flag.Arg(0), flag.Args()[1:]...)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(*w), Rows: uint16(*h)})
	if err != nil {
		fmt.Fprintln(os.Stderr, "start:", err)
		os.Exit(1)
	}
	em := vt.NewEmulator(*w, *h)
	var mu sync.Mutex
	var all bytes.Buffer
	done := make(chan struct{})
	go func() { // program output -> emulator
		buf := make([]byte, 32*1024)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				mu.Lock()
				all.Write(buf[:n])
				_, _ = em.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				close(done)
				return
			}
		}
	}()
	go func() { _, _ = io.Copy(f, em) }() // terminal replies (e.g. background color) -> program

	for _, tok := range strings.Split(*script, ",") {
		tok = strings.TrimSpace(tok)
		switch {
		case tok == "":
		case strings.HasPrefix(tok, "w") && isNum(tok[1:]):
			ms, _ := strconv.Atoi(tok[1:])
			time.Sleep(time.Duration(ms) * time.Millisecond)
		default:
			_, _ = f.Write([]byte(keyBytes(tok)))
			time.Sleep(120 * time.Millisecond)
		}
	}
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	screen := em.String()
	if *ansi {
		screen = em.Render()
	}
	mu.Unlock()

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	status := "still running (killed)"
	select {
	case err := <-exited:
		status = "exited ok"
		if err != nil {
			status = "exited: " + err.Error()
		}
	case <-time.After(1500 * time.Millisecond):
		_ = cmd.Process.Kill()
		<-exited
	}
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
	}
	if *raw != "" {
		_ = os.WriteFile(*raw, all.Bytes(), 0o644)
	}
	restored := bytes.Contains(all.Bytes(), []byte("\x1b[?1049l"))
	fmt.Println(screen)
	fmt.Fprintf(os.Stderr, "termshot: %dx%d, %s, alt-screen restored: %v, %d bytes\n", *w, *h, status, restored, all.Len())
}

func isNum(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil && s != ""
}

func keyBytes(k string) string {
	switch k {
	case "enter":
		return "\r"
	case "esc":
		return "\x1b"
	case "space":
		return " "
	case "tab":
		return "\t"
	case "up":
		return "\x1b[A"
	case "down":
		return "\x1b[B"
	case "right":
		return "\x1b[C"
	case "left":
		return "\x1b[D"
	case "ctrl+c":
		return "\x03"
	case "comma":
		return ","
	}
	return k
}
