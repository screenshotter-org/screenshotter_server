package middleware

import (
	"net/http"
	"time"
)

// BodyReadTimeout is how long a client may take to send a request body.
//
// It is generous on purpose. A full-resolution screenshot from a high-DPI
// display reaches tens of megabytes, and a client on a slow connection needs
// minutes to send that, so a body deadline sized for the common case rejects
// the uploads this server exists to accept. server.max_upload_mb caps the size
// separately; this caps the time.
const BodyReadTimeout = 5 * time.Minute

// LimitBodyReadTime bounds how long a client may take to send the request body
// of a state-changing request, the only ones that carry one. Safe methods pass
// through unchanged.
//
// The bound lives here rather than on the http.Server because ReadTimeout
// covers headers and body together: one value then has to serve both, and a
// value short enough to protect the headers rejects large uploads. A writer
// that cannot carry a deadline (a test recorder, for example) leaves the
// request unbounded in time, as it was before this middleware existed, and the
// handler's size cap still applies.
func LimitBodyReadTime(timeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}
			// The error is not actionable: the request carries no deadline
			// when the writer does not support one, and the handler reports any
			// resulting read failure on its own.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(timeout))
			next.ServeHTTP(w, r)
		})
	}
}
