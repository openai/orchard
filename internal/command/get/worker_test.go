package get_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cirruslabs/orchard/internal/command/get"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestGetWorkerUsage(t *testing.T) {
	const name = "alder"
	const flag = "--show-usage"
	const worker = `{"name":"alder","resources":{
		"build-licenses":2,"org.cirruslabs.logical-cores":12,"org.cirruslabs.memory-mib":32768,"org.cirruslabs.tart-vms":2
	}}`
	const vms = `[
		{"worker":"alder","status":"running",
		 "resources":{"build-licenses":1,"org.cirruslabs.memory-mib":24576,"org.cirruslabs.tart-vms":1}},
		{"worker":"alder","status":"failed","conditions":[{"type":"scheduled","state":"true"}],
		 "resources":{"":1,"build-licenses":2,"license":1,"license ":2,"retired\nlicense\u001b":1,"retired\\nlicense":2}},
		{"worker":"alder","conditions":[{"type":"scheduled","state":"false"}],
		 "resources":{"org.cirruslabs.memory-mib":16384}},
		{"worker":"alder","status":"running","assignedCPU":4,"assignedMemory":8192,"resources":{}},
		{"worker":"birch","status":"running","resources":{"org.cirruslabs.tart-vms":1}}
	]`
	for _, tc := range []struct {
		name        string
		args        []string
		wantVMReads int
		listFails   bool
		writeFails  bool
	}{
		{name: "default", args: []string{name}},
		{name: "field", args: []string{"alder/name", flag}},
		{name: "reservations", args: []string{flag, name}, wantVMReads: 1},
		{name: "list error", args: []string{name, flag}, wantVMReads: 1, listFails: true},
		{name: "usage write error", args: []string{name, flag}, wantVMReads: 1, writeFails: true},
		{name: "default write error", args: []string{name}, writeFails: true},
		{name: "field write error", args: []string{"alder/name", flag}, writeFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var workerReads, vmReads int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				switch r.URL.Path {
				case "/v1/workers/alder":
					workerReads++
					fmt.Fprint(w, worker)
				case "/v1/vms":
					vmReads++
					assert.Equal(t, "worker=alder", r.URL.Query().Get("filter"))
					if tc.listFails {
						http.Error(w, "VM listing unavailable", http.StatusServiceUnavailable)
						return
					}
					fmt.Fprint(w, vms)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Setenv("ORCHARD_HOME", t.TempDir())
			t.Setenv("ORCHARD_URL", server.URL)
			t.Setenv("ORCHARD_SERVICE_ACCOUNT_NAME", "")
			t.Setenv("ORCHARD_SERVICE_ACCOUNT_TOKEN", "")
			cmd := get.NewCommand()
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			var output bytes.Buffer
			cmd.SetOut(&output)
			if tc.writeFails {
				cmd.SetOut(closedWriter{})
			}
			cmd.SetArgs(append([]string{"worker"}, tc.args...))
			err := cmd.Execute()
			server.Close()
			require.Equal(t, 1, workerReads)
			require.Equal(t, tc.wantVMReads, vmReads)
			if tc.writeFails {
				require.ErrorIs(t, err, io.ErrClosedPipe)
				return
			}
			if tc.listFails {
				require.Error(t, err)
				require.Empty(t, output.String())
				return
			}
			require.NoError(t, err)
			switch tc.name {
			case "default":
				require.Contains(t, output.String(), "org.cirruslabs.memory-mib: 32768")
				require.NotContains(t, output.String(), "Reserved")
			case "field":
				require.Equal(t, "alder\n", output.String())
			case "reservations":
				requireUsageTable(t, output.String())
			}
		})
	}
}

func requireUsageTable(t *testing.T, output string) {
	t.Helper()
	_, usage, ok := strings.Cut(output, "\n\n")
	require.True(t, ok)

	var rows [][]string
	for line := range strings.SplitSeq(strings.TrimSuffix(usage, "\n"), "\n") {
		cells := strings.Split(line, "\t")
		for i := range cells {
			cells[i] = strings.TrimRight(cells[i], " ")
		}
		rows = append(rows, cells)
	}
	require.Equal(t, [][]string{
		{"Resource", "Advertised", "Reserved", "Available"},
		{`""`, "0", "1", "0"},
		{"build-licenses", "2", "3", "0"},
		{"license", "0", "1", "0"},
		{`"license "`, "0", "2", "0"},
		{"org.cirruslabs.logical-cores", "12", "0", "12"},
		{"org.cirruslabs.memory-mib", "32768", "24576", "8192"},
		{"org.cirruslabs.tart-vms", "2", "1", "1"},
		{`retired\nlicense\x1b`, "0", "1", "0"},
		{`retired\\nlicense`, "0", "2", "0"},
	}, rows)
}
