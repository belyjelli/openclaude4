package ocrpc

import (
	"context"
	"crypto/subtle"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// UnaryTokenAuth rejects unary calls whose "authorization" metadata is not
// "Bearer <token>". The service runs Bash and the file tools with the server
// process's privileges, so an unauthenticated caller has the run of the host.
func UnaryTokenAuth(token string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := checkBearer(ctx, token); err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

// StreamTokenAuth is [UnaryTokenAuth] for streaming calls, including Chat.
func StreamTokenAuth(token string) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if err := checkBearer(ss.Context(), token); err != nil {
			return err
		}
		return handler(srv, ss)
	}
}

func checkBearer(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "missing authorization metadata")
	}
	for _, v := range md.Get("authorization") {
		got := strings.TrimSpace(v)
		// The scheme is case-insensitive per RFC 7235, and clients differ.
		if len(got) >= 7 && strings.EqualFold(got[:7], "Bearer ") {
			got = strings.TrimSpace(got[7:])
		}
		// Constant time, so a caller cannot recover the token byte by byte from
		// response timing.
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1 {
			return nil
		}
	}
	return status.Error(codes.Unauthenticated, "invalid or missing bearer token")
}
