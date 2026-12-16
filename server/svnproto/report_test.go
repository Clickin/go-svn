package svnproto

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/rasvn"
	"github.com/otuschhoff/go-svn/svn"
)

func TestReportParsing(t *testing.T) {
	yes, no := rasvn.Word("true"), rasvn.Word("false")
	head := rasvn.List()
	url := "svn://h/repo/other"
	for _, tc := range []struct {
		cmd  string
		args []rasvn.Item
		want reportRequest
	}{
		{"update", []rasvn.Item{head, str("./a//b"), no}, reportRequest{rev: -1, target: "a/b", depth: svn.DepthFiles}},
		{"update", []rasvn.Item{head, str(""), yes, rasvn.Word("empty"), yes, yes}, reportRequest{rev: -1, depth: svn.DepthEmpty, copyfrom: true, ignore: true}},
		{"switch", []rasvn.Item{head, str(""), yes, str(url)}, reportRequest{rev: -1, url: url, ignore: true, depth: svn.DepthInfinity}},
		{"status", []rasvn.Item{str(""), no}, reportRequest{rev: -1, depth: svn.DepthEmpty}},
		{"diff", []rasvn.Item{head, str(""), no, yes, str(url)}, reportRequest{rev: -1, depth: svn.DepthFiles, url: url, ignore: true, text: true}},
	} {
		if got, err := parseReport(tc.cmd, tc.args); err != nil || got != tc.want {
			t.Errorf("%s: %+v %v, want %+v", tc.cmd, got, err, tc.want)
		}
	}
	e, err := parseReportEntry("link-path", []rasvn.Item{str("a/./b"), str(url), rasvn.Number(2), yes, rasvn.List(str("token")), rasvn.Word("files")})
	if err != nil || e != (reportEntry{path: "a/b", url: url, rev: 2, empty: true, token: "token", depth: svn.DepthFiles}) {
		t.Fatal(e, err)
	}
	if e, err = parseReportEntry("set-path", []rasvn.Item{str(""), rasvn.Number(0), no}); err != nil || e.depth != svn.DepthInfinity {
		t.Fatal(e, err)
	}
	if _, err = parseReportEntry("delete-path", []rasvn.Item{str("../escape")}); err == nil {
		t.Fatal("accepted traversal")
	}
	if _, err = parseReportEntry("set-path", []rasvn.Item{str(""), no}); err == nil {
		t.Fatal("accepted invalid revision")
	}
}

type failedReporter struct {
	ra.Reporter
	calls   int
	aborted bool
}

func (r *failedReporter) DeletePath(context.Context, string) error {
	r.calls++
	return svn.ErrReposBadRevisionReport
}
func (r *failedReporter) AbortReport(context.Context) error { r.aborted = true; return nil }

func TestReportFailureAtEnd(t *testing.T) {
	for _, end := range []string{"finish-report", "abort-report"} {
		var out bytes.Buffer
		input := "( delete-path ( 1:a ) ) ( delete-path ( 1:b ) ) ( set-path ( 0: 1 false ) ) ( " + end + " ( ) ) ( next ( ) ) "
		c := connection{reader: rasvn.NewReader(strings.NewReader(input)), writer: rasvn.NewWriter(&out)}
		r := &failedReporter{}
		if err := c.acceptReport(t.Context(), r, nil, ""); err != nil {
			t.Fatal(err)
		}
		var next string
		if err := c.read("w", &next); err != nil || next != "next" || r.calls != 1 || !r.aborted {
			t.Fatalf("%s: %s %v %+v", end, next, err, r)
		}
		prefix := ""
		if end == "finish-report" {
			prefix = "( success ( ( ) 0: ) ) "
		}
		if !strings.HasPrefix(out.String(), fmt.Sprintf("%s( failure ( ( %d ", prefix, svn.ErrReposBadRevisionReport)) || strings.Count(out.String(), "failure") != 1 {
			t.Fatal(out.String())
		}
	}
}

type countReporter struct{ failedReporter }

func (r *countReporter) SetPath(context.Context, string, svn.Revnum, svn.Depth, bool, string) error {
	r.calls++
	return nil
}

func TestReportBudget(t *testing.T) {
	const n = 65536
	entry := "( set-path ( 65536:" + strings.Repeat("x", n) + " 0 false ) ) "
	var inputs []io.Reader
	for range 1025 {
		inputs = append(inputs, strings.NewReader(entry))
	}
	c := connection{reader: rasvn.NewReader(io.MultiReader(inputs...))}
	r := new(countReporter)
	if err := c.acceptReport(t.Context(), r, nil, ""); err != svn.ErrRASvnRequestSize || !r.aborted || r.calls > 1024 {
		t.Fatalf("%v: %+v", err, r)
	}
}

func TestReportClientAbort(t *testing.T) {
	for _, response := range []string{"abort-edit", "failure", "disconnect"} {
		t.Run(response, func(t *testing.T) {
			s := newServer(t)
			client, peer := net.Pipe()
			defer client.Close()
			client.SetDeadline(time.Now().Add(5 * time.Second))
			done := make(chan error, 1)
			go func() { done <- s.ServeConn(t.Context(), peer, "") }()
			r := rasvn.NewReader(client)
			read := func() rasvn.Item {
				t.Helper()
				item, err := r.Decode()
				if err != nil {
					t.Fatal(err)
				}
				return item
			}
			send := func(cmd string) {
				t.Helper()
				if _, err := io.WriteString(client, cmd); err != nil {
					t.Fatal(err)
				}
			}
			expect := func(word string) {
				t.Helper()
				if v := read(); v.List[0].Word != word {
					t.Fatalf("expected %s, got %v", word, v)
				}
			}
			expect("success")
			send(hello)
			expect("success")
			send("( ANONYMOUS ( ) ) ")
			expect("success")
			expect("success")
			send("( update ( ( ) 0: true ) ) ")
			expect("success")
			send("( set-path ( 0: 0 true ) ) ( finish-report ( ) ) ")
			expect("success")
			expect("target-rev")
			switch response {
			case "disconnect":
				client.Close()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("server blocked after disconnect")
				}
				return
			case "failure":
				send("( failure ( ( 200015 4:stop 0: 0 ) ) ) ")
			default:
				send("( abort-edit ( ) ) ")
			}
			for read().List[0].Word != "abort-edit" {
			}
			expect("failure")
			if response == "failure" {
				send("( success ( ) ) ")
				expect("failure") // A stray acknowledgement is an unknown command.
			}
			send("( get-latest-rev ( ) ) ")
			expect("success")
			expect("success")
			client.Close()
			if err := <-done; err != nil && !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
		})
	}
}
