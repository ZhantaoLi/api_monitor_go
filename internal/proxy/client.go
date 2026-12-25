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
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			scheme := req.URL.Scheme
			if scheme != "http" && scheme != "https" {
				return http.ErrUseLastResponse
			}
			if len(via) > 0 && !equalHost(req.URL.Host, via[0].URL.Host) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	if !streaming {
		if timeoutS <= 0 {
			timeoutS = 30
		}
		client.Timeout = time.Duration(timeoutS * float64(time.Second))
	}
	return client
}

func equalHost(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
