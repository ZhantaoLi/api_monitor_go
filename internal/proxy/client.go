package proxy

import (
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"time"
)

var (
	verifiedTransportOnce   sync.Once
	verifiedTransport       *http.Transport
	unverifiedTransportOnce sync.Once
	unverifiedTransport     *http.Transport
)

func newSharedTransport(verifySSL bool) *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: !verifySSL,
		},
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 20,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
	}
}

func sharedProxyTransport(verifySSL bool) *http.Transport {
	if verifySSL {
		verifiedTransportOnce.Do(func() {
			verifiedTransport = newSharedTransport(true)
		})
		return verifiedTransport
	}
	unverifiedTransportOnce.Do(func() {
		unverifiedTransport = newSharedTransport(false)
	})
	return unverifiedTransport
}

func newProxyHTTPClient(timeoutS float64, verifySSL bool, streaming bool) *http.Client {
	client := &http.Client{
		Transport: sharedProxyTransport(verifySSL),
	}
	if !streaming {
		if timeoutS <= 0 {
			timeoutS = 30
		}
		client.Timeout = time.Duration(timeoutS * float64(time.Second))
	}
	return client
}
