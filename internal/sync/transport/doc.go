// Package transport exposes the sync context over the network: the TCP
// progress-sync server (docs/CONTRACTS.md, TCP progress sync).
//
// Usage:
//
//	srv := transport.NewTCPServer(cfg.TCPAddr, tokens, log)
//	// optional: srv.AuthTimeout, srv.WriteTimeout (defaults 5s each)
//	go srv.Run(ctx) // blocks until ctx is cancelled
//
// Run listens on its own; call Listen first when the bound address is needed
// before serving (for example tests on 127.0.0.1:0 read it with Addr).
//
// TCPServer implements library/domain.ProgressPublisher. PublishProgress only
// queues each line on a session's buffered channel; a per-session goroutine
// writes it under WriteTimeout. A session whose write fails or times out, or
// whose queue is full, is dropped without affecting the others.
//
// Owner: Van Tran.
package transport
