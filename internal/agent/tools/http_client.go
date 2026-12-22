package tools

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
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

// metadataAddresses are where cloud hosts serve credentials: AWS and the
// clouds that copied it, ECS, EKS, Alibaba, and AWS and Google over IPv6.
var metadataAddresses = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"),
	netip.MustParseAddr("169.254.170.2"),
	netip.MustParseAddr("169.254.170.23"),
	netip.MustParseAddr("100.100.100.200"),
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("fd20:ce::254"),
}

// refuseMetadata rejects the addresses cloud hosts serve credentials on. It
// runs on each resolved address, so redirects and DNS names cannot dodge it.
func refuseMetadata(_, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := addr.Addr().Unmap().WithZone(""); slices.Contains(metadataAddresses, ip) {
		return fmt.Errorf("refusing to connect to cloud metadata address %s", ip)
	}
	return nil
}
