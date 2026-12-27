package http

import (
	"context"
	"net/http"
)

// A confirmed restore runs to its end whether or not the client is still there
// (ADR-061): a phone that locks or loses its signal cancels the request's context,
// and must not cancel the restore. A server shutdown still does.

type serverLifeKey struct{}

// WithServerLife carries life, the context the server ends when it stops waiting for
// the requests still running, in a request's context. serve sets it on every request;
// without it (a test) nothing but a time limit stops a request that outlives its client.
func WithServerLife(ctx, life context.Context) context.Context {
	return context.WithValue(ctx, serverLifeKey{}, life)
}

// outliveClient is r on a context the client leaving does not cancel. It keeps r's
// values (the session, the request ID) and ends with the server's life. gone reports
// whether the client has left. The caller must call done.
func outliveClient(r *http.Request) (out *http.Request, gone func() bool, done func()) {
	client := r.Context()
	ctx, cancel := context.WithCancel(context.WithoutCancel(client))
	stop := func() bool { return true }
	if life, ok := client.Value(serverLifeKey{}).(context.Context); ok {
		stop = context.AfterFunc(life, cancel)
	}
	return r.WithContext(ctx), func() bool { return client.Err() != nil }, func() { stop(); cancel() }
}
