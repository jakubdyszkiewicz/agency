// Package docsite serves the documentation site embedded in the agency binary.
//
// `mise run docs:build` writes the static site into dist/. A binary built
// without it still compiles; its documentation pages answer 404.
package docsite

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var embedded embed.FS

// Handler serves the embedded documentation below prefix, which must end in
// a slash, for example "/docs/".
func Handler(prefix string) http.Handler {
	site, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err)
	}
	return handler(prefix, site)
}

func handler(prefix string, site fs.FS) http.Handler {
	if _, err := fs.Stat(site, "index.html"); err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "documentation is not built into this agency binary; build it with `mise run build`", http.StatusNotFound)
		})
	}
	files := http.StripPrefix(prefix, http.FileServerFS(site))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		files.ServeHTTP(w, r)
	})
}
