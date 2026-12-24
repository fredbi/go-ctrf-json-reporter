package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ctrf-io/go-ctrf-json-reporter/ctrf"
	"github.com/stretchr/testify/require"
)

func symlink(t *testing.T, target, link string) {
	t.Helper()

	if err := os.Symlink(filepath.FromSlash(target), link); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err) // may need privileges on Windows
	}
}

func hardlink(t *testing.T, target, link string) {
	t.Helper()

	if err := os.Link(target, link); err != nil {
		t.Skipf("cannot create a hard link: %v", err)
	}
}

func mkdir(t *testing.T, dir string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(dir, 0o755))
}

// readTestName returns the name of the only test in the report at path.
func readTestName(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var report ctrf.Report
	require.NoErrorf(t, json.Unmarshal(data, &report), "%s: %s", path, data)
	require.Len(t, report.Results.Tests, 1)

	return report.Results.Tests[0].Name
}

// TestOutputCollisions converts in/linux.json and in/windows.json when some outputs lead to a file already in use.
func TestOutputCollisions(t *testing.T) {
	inputs := map[string]string{
		"in/linux.json":   passingStream("TestLinux"),
		"in/windows.json": passingStream("TestWindows"),
	}

	for _, test := range []struct {
		name     string
		output   string
		setup    func(t *testing.T)
		rejected int
		shared   string // file that both outputs lead to: it must hold one whole report
	}{
		{
			name:   "separate directories",
			output: "out/{input}/report.json",
			setup: func(t *testing.T) {
				t.Helper()
				mkdir(t, "out/linux")
				mkdir(t, "out/windows")
			},
		},
		{
			name:   "one existing file longer than the report",
			output: "out/{input}.json",
			setup: func(t *testing.T) {
				t.Helper()
				require.NoError(t, os.WriteFile("out/linux.json", bytes.Repeat([]byte("x"), 100_000), 0o600))
			},
		},
		{
			name:   "directories linked together",
			output: "out/{input}/report.json",
			setup: func(t *testing.T) {
				t.Helper()
				mkdir(t, "out/shared")
				symlink(t, "shared", "out/linux")
				symlink(t, "shared", "out/windows")
			},
			rejected: 1,
			shared:   "out/shared/report.json",
		},
		{
			name:   "hard-linked outputs",
			output: "out/{input}.json",
			setup: func(t *testing.T) {
				t.Helper()
				require.NoError(t, os.WriteFile("out/linux.json", nil, 0o600))
				hardlink(t, "out/linux.json", "out/windows.json")
			},
			rejected: 1,
			shared:   "out/linux.json",
		},
		{
			name:   "links to one missing file",
			output: "out/{input}.json",
			setup: func(t *testing.T) {
				t.Helper()
				symlink(t, "shared.json", "out/linux.json")
				symlink(t, "../out/shared.json", "out/windows.json")
			},
			rejected: 1,
			shared:   "out/shared.json",
		},
		{
			name:   "link to the other output",
			output: "out/{input}.json",
			setup: func(t *testing.T) {
				t.Helper()
				symlink(t, "windows.json", "out/linux.json")
			},
			rejected: 1,
			shared:   "out/windows.json",
		},
		{
			name:     "same path as the input",
			output:   "in/{input}.json",
			rejected: 2,
		},
		{
			name:   "input directory through a link",
			output: "link/{input}.json",
			setup: func(t *testing.T) {
				t.Helper()
				symlink(t, "in", "link")
			},
			rejected: 2,
		},
		{
			name:   "output hard-linked to the other input",
			output: "out/{input}.json",
			setup: func(t *testing.T) {
				t.Helper()
				hardlink(t, "in/windows.json", "out/linux.json")
			},
			rejected: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			chdir(t, writeFiles(t, inputs))
			mkdir(t, "out")
			if test.setup != nil {
				test.setup(t)
			}

			var stdout, stderr bytes.Buffer
			cmd := freshContext(&stdout, nil)
			cmd.errWriter = &stderr
			cmd.args = []string{"in"}
			cmd.outputFile = test.output
			err := executeInputs(cmd)

			for input, content := range inputs {
				data, err := os.ReadFile(input)
				require.NoError(t, err)
				require.Equal(t, content, string(data), "%s was overwritten", input)
			}
			require.Equal(t, test.rejected, strings.Count(stderr.String(), "is the same file as the"), stderr.String())
			require.Equal(t, len(inputs)-test.rejected, strings.Count(stdout.String(), " -> "), stdout.String())
			if test.shared != "" {
				require.Contains(t, []string{"TestLinux", "TestWindows"}, readTestName(t, test.shared))
			}
			if test.rejected > 0 {
				require.ErrorContains(t, err, "could not be converted")

				return
			}
			require.NoError(t, err)
			require.Equal(t, "TestLinux", readTestName(t, strings.ReplaceAll(test.output, "{input}", "linux")))
			require.Equal(t, "TestWindows", readTestName(t, strings.ReplaceAll(test.output, "{input}", "windows")))
		})
	}
}

// Two outputs that differ by case are the same file on macOS and Windows by default, and two files on Linux.
func TestOutputsDifferingByCase(t *testing.T) {
	chdir(t, writeFiles(t, map[string]string{
		"a/Linux.json": passingStream("TestUpper"),
		"b/linux.json": passingStream("TestLower"),
		"probe":        "",
	}))
	mkdir(t, "out")
	_, err := os.Stat("PROBE")
	ignoresCase := err == nil
	t.Logf("the file system ignores case: %t", ignoresCase)

	cmd := freshContext(new(bytes.Buffer), nil)
	cmd.args = []string{"a", "b"}
	cmd.outputFile = "out/{input}.json"
	err = executeInputs(cmd)
	if ignoresCase {
		require.EqualError(t, err, "1 of 2 inputs could not be converted")
		require.Contains(t, []string{"TestUpper", "TestLower"}, readTestName(t, "out/linux.json"))

		return
	}
	require.NoError(t, err)
	require.Equal(t, "TestUpper", readTestName(t, "out/Linux.json"))
	require.Equal(t, "TestLower", readTestName(t, "out/linux.json"))
}

func TestParentOfLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip(`Windows resolves "link/.." before it follows the link`)
	}
	chdir(t, writeFiles(t, map[string]string{"real/cell.json": passingStream("TestA")}))
	mkdir(t, "real/child")
	symlink(t, "real/child", "link")

	cmd := freshContext(new(bytes.Buffer), nil)
	cmd.args = []string{"link/../cell.json"}
	cmd.outputFile = "link/../out_{input}.json"
	require.NoError(t, executeInputs(cmd))
	require.Equal(t, "TestA", readTestName(t, "real/out_cell.json"))
}
