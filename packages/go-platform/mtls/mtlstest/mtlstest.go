// Package mtlstest builds contexts that look like a call from a verified
// workload, for tests of handlers that check mtls.PeerIdentity.
package mtlstest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/url"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/mtls"
)

// WithIdentity returns ctx as if the caller presented the certificate of the
// workload called name (for example "api-gateway").
func WithIdentity(ctx context.Context, name string) context.Context {
	cert := &x509.Certificate{URIs: []*url.URL{{Scheme: "spiffe", Host: mtls.TrustDomain, Path: "/" + name}}}
	info := credentials.TLSInfo{State: tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}}}
	return peer.NewContext(ctx, &peer.Peer{AuthInfo: info})
}
