package mcpserver

import (
	"context"
	"io"
	"log/slog"

	"lore/internal/auth"
	"lore/internal/core"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func RunStdio(ctx context.Context, service *core.Service, principal auth.Principal, input io.Reader, output io.Writer, logger *slog.Logger, options Options) error {
	transport := &mcp.IOTransport{
		Reader: readCloser{Reader: input},
		Writer: writeCloser{Writer: output},
	}
	return NewWithOptions(service, principal, logger, options).Run(ctx, transport)
}

type readCloser struct {
	io.Reader
}

func (readCloser) Close() error { return nil }

type writeCloser struct {
	io.Writer
}

func (writeCloser) Close() error { return nil }
