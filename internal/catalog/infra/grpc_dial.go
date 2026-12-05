package infra

import (
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials/insecure"
)

// reconnect caps gRPC's reconnect backoff. The default starts at 1s and grows
// to 2 minutes, so after the catalog restarts the backend kept answering 503
// for seconds. With jitter the gap between attempts stays under 600ms.
var reconnect = backoff.Config{
	BaseDelay:  100 * time.Millisecond,
	Multiplier: 1.6,
	Jitter:     0.2,
	MaxDelay:   500 * time.Millisecond,
}

// DialOptions are the options for the backend's connection to the catalog.
func DialOptions() []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		// MinConnectTimeout is gRPC's default; WithConnectParams would
		// otherwise set it to 0 and cut each connect attempt short.
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: reconnect, MinConnectTimeout: 20 * time.Second}),
	}
}
