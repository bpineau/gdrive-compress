package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

func TestReplaceChecksCurrentFile(t *testing.T) {
	for _, tc := range []struct {
		owner               bool
		version             int
		conditionalConflict bool
		wantPatches         int
		wantOK              bool
	}{{false, 2, false, 0, false}, {true, 3, false, 0, false}, {true, 2, true, 1, false}, {true, 2, false, 1, true}} {
		var patches int
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == "GET" {
				w.Header().Set("ETag", `"original"`)
				fmt.Fprintf(w, `{"ownedByMe":%t,"version":"%d","md5Checksum":"abc","modifiedTime":"date","mimeType":"image/jpeg"}`, tc.owner, tc.version)
				return
			}
			patches++
			if r.Method != "PATCH" || r.Header.Get("If-Match") != `"original"` {
				t.Error("unguarded or unexpected upload")
			}
			if tc.conditionalConflict {
				http.Error(w, "conflict", 412)
				return
			}
			fmt.Fprint(w, "{}")
		}))
		srv, err := drive.NewService(context.Background(), option.WithEndpoint(s.URL+"/"), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}
		err = replaceContent(context.Background(), srv, imgFile{ID: "test", Version: 2, ModifiedTime: "date", MD5: "abc"}, []byte("test"))
		s.Close()
		if (err == nil) != tc.wantOK || patches != tc.wantPatches {
			t.Fatalf("%+v: %v, %d patches", tc, err, patches)
		}
	}
}

func TestResumeComparesJPEGAndTarget(t *testing.T) {
	e := logEntry{MD5: "abc", Target: 1234}
	if !e.matches("abc", 55, 1234) || e.matches("changed", 55, 1234) || e.matches("abc", 55, 1024) {
		t.Fatal("incorrect resume decision")
	}
}
func TestListOnlyOwnedJPEGs(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("q"), "'me' in owners") {
			t.Error("includes shared files")
		}
		fmt.Fprint(w, `{"files":[]}`)
	}))
	defer s.Close()
	srv, err := drive.NewService(context.Background(), option.WithEndpoint(s.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = listImages(context.Background(), srv, 1, nil, 0, 600*1024); err != nil {
		t.Fatal(err)
	}
}
