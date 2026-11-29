package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"agency/internal/api"
	middleware "github.com/oapi-codegen/nethttp-middleware"
)

type originalContentTypeKey struct{}

// requestValidation validates routed requests against the embedded contract.
func requestValidation() api.MiddlewareFunc {
	spec, err := api.GetSwagger()
	if err != nil {
		panic(err)
	}
	// Authentication is performed by the outer HTTP middleware.
	spec.Security = nil
	validator := middleware.OapiRequestValidatorWithOptions(spec, &middleware.Options{DoNotValidateServers: true, ErrorHandler: func(w http.ResponseWriter, message string, status int) { writeError(w, status, message) }})
	return func(next http.Handler) http.Handler {
		validated := validator(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if original, ok := r.Context().Value(originalContentTypeKey{}).(string); ok {
				r.Header.Set("Content-Type", original)
			}
			next.ServeHTTP(w, r)
		}))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Every operation with a body (POST, PATCH and PUT) is bounded
			// before the contract validator and the handlers read it.
			if r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodPut {
				upload := strings.HasSuffix(r.URL.Path, "/attachments")
				limit := int64(1 << 20)
				if upload {
					limit = maxAttachmentSize
				}
				data, e := io.ReadAll(io.LimitReader(r.Body, limit+1))
				if e != nil {
					writeError(w, 400, "invalid request body: "+e.Error())
					return
				}
				if int64(len(data)) > limit {
					if upload {
						media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
						writeError(w, 413, attachmentTooLarge{video: strings.HasPrefix(media, "video/")}.Error())
					} else {
						writeError(w, 400, "request body exceeds size limit")
					}
					return
				}
				if !upload && len(data) > 0 {
					d := json.NewDecoder(bytes.NewReader(data))
					if e = d.Decode(new(any)); e != nil {
						writeError(w, 400, "invalid JSON: "+e.Error())
						return
					}
					if e = d.Decode(new(any)); e != io.EOF {
						writeError(w, 400, "expected one JSON object")
						return
					}
				}
				r.Body = io.NopCloser(bytes.NewReader(data))
				r.Header = r.Header.Clone()
				if upload {
					r = r.WithContext(context.WithValue(r.Context(), originalContentTypeKey{}, r.Header.Get("Content-Type")))
					r.Header.Set("Content-Type", "application/octet-stream")
				} else {
					r.Header.Set("Content-Type", "application/json")
				}
			}
			validated.ServeHTTP(w, r)
		})
	}
}
