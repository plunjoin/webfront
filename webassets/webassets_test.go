package webassets

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestOpenReturnsRegisteredRoot(t *testing.T) {
	name := "test/web/dist"
	root := fstest.MapFS{
		"index.html":       {Data: []byte("ok")},
		"assets/client.js": {Data: []byte("console.log(1)")},
	}
	SetFS(name, root)

	got, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"index.html", "assets/client.js"} {
		if _, err := fs.ReadFile(got, file); err != nil {
			t.Fatalf("ReadFile(%s): %v", file, err)
		}
	}
}
