package server

import "net/http"

// DocsPath is where the server publishes its documentation site.
const DocsPath = "/docs/"

// Routes publishes the documentation without authentication at DocsPath and
// sends the bare root there. Everything else, including /api/, goes to the
// authenticated API.
func Routes(api, docs http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(DocsPath, docs)
	mux.Handle("GET /{$}", http.RedirectHandler(DocsPath, http.StatusFound))
	mux.Handle("/", api)
	return mux
}
