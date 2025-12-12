package main

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cespare/fswatch"
	"github.com/zeebo/blake3"
)

var (
	dir        = flag.String("dir", ".", "watched directory")
	glob       = flag.String("glob", "*", "file matcher")
	build      = flag.String("build", "", "build command")
	run        = flag.String("run", "", "run command")
	quiescence = flag.Duration("quiescence", 100*time.Millisecond,
		"quiescence period after a change before triggering build")
)

func logf(format string, args ...interface{}) {
	fmt.Printf("--- %s\n", fmt.Sprintf(format, args...))
}

var (
	hashes = map[string][32]byte{}
	hasher = blake3.New()
)

func main() {
	flag.Parse()
	if *build == "" && *run == "" {
		fmt.Fprintln(os.Stderr, "error: must specify run and/or build.")
		flag.Usage()
		os.Exit(1)
	}

	_ = filepath.Walk(*dir, func(path string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		_ = matches([]string{path})
		return nil
	})

	evs, errs, err := fswatch.Watch(*dir, *quiescence)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fswatch error: %v\n", err)
		os.Exit(1)
	}

	for {
		if err := attemptBuild(); err == nil {
			startRun()
		}

	events:
		for {
			select {
			case files := <-evs:
				if !matches(files) {
					continue
				}
				break events
			case err := <-errs:
				logf("watch error: %v", err)
			}
			time.Sleep(time.Second)
		}
	}
}

func contentsChanged(file string) bool {
	fh, err := os.Open(file)
	if err != nil {
		return false
	}
	defer fh.Close()

	hasher.Reset()
	if _, err := io.Copy(hasher, fh); err != nil {
		return false
	}
	var sum [32]byte
	hasher.Sum(sum[:0])

	got, ok := hashes[file]
	hashes[file] = sum

	return !ok || got != sum
}

func matches(files []string) (match bool) {
	for _, file := range files {
		if rel, err := filepath.Rel(*dir, file); err == nil {
			file = rel
		}
		if ok, _ := filepath.Match(*glob, filepath.Base(file)); ok {
			if contentsChanged(file) {
				match = true
			}
		}
	}
	return match
}

func command(prog string, args ...string) *exec.Cmd {
	cmd := exec.Command(prog, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(), "LIVE=yes")
	return cmd
}

func attemptBuild() error {
	parts := strings.Fields(*build)
	if len(parts) == 0 {
		return nil
	}
	logf("starting build...")
	defer logf("build finished")
	return command(parts[0], parts[1:]...).Run()
}

var (
	running *exec.Cmd
	done    = make(chan struct{})
)

func startRun() {
	parts := strings.Fields(*run)
	if len(parts) == 0 {
		return
	}

	if running != nil {
		logf("killing old run with pid=%d...", running.Process.Pid)
		running.Process.Kill()
		running.Wait()
		running = nil
		<-done
	}

	cmd := command(parts[0], parts[1:]...)
	logf("starting run...")
	if err := cmd.Start(); err == nil {
		logf("run started with pid=%d", cmd.Process.Pid)
		go func() {
			cmd.Wait()
			logf("run finished with pid=%d", cmd.Process.Pid)
			done <- struct{}{}
		}()
		running = cmd
	}
}
