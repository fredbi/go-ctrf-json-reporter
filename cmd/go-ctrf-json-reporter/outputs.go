package main

import (
	"fmt"
	"io/fs"
	"os"
	"sync"

	"github.com/ctrf-io/go-ctrf-json-reporter/ctrf"
)

const outputPerm = 0o666 // before umask, as os.Create

// outputWriter writes reports to files. It never writes over an input, nor twice to the same file.
//
// It opens each output, then compares the open file with the others using [os.SameFile]. Paths are not compared:
// the file system resolves links, ".." and letter case.
//
// Call protect for every input before the first call to write. Calls to write may be concurrent.
type outputWriter struct {
	mu      sync.Mutex
	claimed []claimedFile
}

// claimedFile is an input, or a file that already holds a report.
type claimedFile struct {
	info fs.FileInfo
	use  string // "input <path>" or "output of <path>", for errors
}

// protect prevents write from writing over an input.
func (w *outputWriter) protect(input string, info fs.FileInfo) {
	w.claimed = append(w.claimed, claimedFile{info: info, use: "input " + input})
}

// write writes the report of input to path. It returns an error and leaves the file unchanged when the file is claimed.
func (w *outputWriter) write(path, input string, report *ctrf.Report) error {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, outputPerm) // no O_TRUNC: the file may be claimed
	if err != nil {
		return err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return err
	}
	if err := w.claim(path, input, info); err != nil {
		return err
	}
	if info.Mode().IsRegular() { // Truncate fails on devices such as /dev/null
		if err := file.Truncate(0); err != nil {
			return err
		}
	}

	return report.Write(file, true)
}

func (w *outputWriter) claim(path, input string, info fs.FileInfo) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	for _, other := range w.claimed {
		if os.SameFile(other.info, info) {
			return fmt.Errorf("%s is the same file as the %s", path, other.use)
		}
	}
	w.claimed = append(w.claimed, claimedFile{info: info, use: "output of " + input})

	return nil
}
