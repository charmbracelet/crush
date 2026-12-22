package tools

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// sharedTransport is the connection pool behind every web tool that is not
// handed its own client. Tools are rebuilt on every turn, so a pool per
// construction would drop keep-alive connections between turns and leave the
// old pool's idle sockets open until they time out.
var sharedTransport = sync.OnceValue(func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: refuseMetadata}
	transport.DialContext = dialer.DialContext
	transport.MaxIdleConns = 100
	transport.MaxIdleConnsPerHost = 10
	transport.IdleConnTimeout = 90 * time.Second
	return transport
})

// DefaultHTTPClient returns a client with the given timeout on the shared
// connection pool. Clients are cheap; the pool is what is worth keeping.
func DefaultHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: sharedTransport(),
	}
}

// awsMetadataIPv6 is the one cloud metadata address that is not link-local.
var awsMetadataIPv6 = netip.MustParseAddr("fd00:ec2::254")

// refuseMetadata rejects the addresses cloud hosts serve credentials on. It
// runs on each resolved address, so redirects and DNS names cannot dodge it.
func refuseMetadata(_, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := addr.Addr().Unmap().WithZone(""); ip.IsLinkLocalUnicast() || ip == awsMetadataIPv6 {
		return fmt.Errorf("refusing to connect to link-local address %s", ip)
	}
	return nil
}
