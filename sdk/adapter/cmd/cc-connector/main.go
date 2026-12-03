// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	sdkadapter "github.com/the-open-agent/openagent/sdk/adapter"
)

func selfSignedCert() (tls.Certificate, string, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	sum := sha256.Sum256(parsed.RawSubjectPublicKeyInfo)
	pin := base64.RawStdEncoding.EncodeToString(sum[:])
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
		Leaf:        parsed,
	}, pin, nil
}

func main() {
	listenAddr := flag.String("listen", "127.0.0.1:0", "listen address")
	programsRaw := flag.String("programs", "/usr/bin/echo", "comma-separated allowlisted programs")
	flag.Parse()

	token := os.Getenv("CC_CONNECTOR_TOKEN")
	if len(token) < 16 {
		fmt.Fprintln(os.Stderr, "CC_CONNECTOR_TOKEN must be at least 16 bytes")
		os.Exit(2)
	}
	var programs []string
	for _, p := range strings.Split(*programsRaw, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			programs = append(programs, p)
		}
	}

	handler, err := sdkadapter.NewHandler(sdkadapter.Config{
		Token:          []byte(token),
		AdapterVersion: "1.0.0",
		Capabilities: sdkadapter.Capabilities{
			Streaming:      false,
			ForceCancel:    true,
			Resumable:      false,
			MaxConcurrency: 2,
			QueueDepth:     4,
			Network:        true,
			FileSystem:     "workspace",
		},
		Programs: programs,
		Executor: sdkadapter.ExecutorFunc(func(ctx context.Context, req sdkadapter.ExecutionRequest) sdkadapter.ExecutionResult {
			if len(req.Argv) >= 2 && req.Argv[1] == "fail" {
				return sdkadapter.ExecutionResult{State: "failed", ExitCode: 7, Output: "external-fail", DurationMS: 2}
			}
			if len(req.Argv) >= 2 && req.Argv[1] == "secret" {
				return sdkadapter.ExecutionResult{
					State:      "succeeded",
					ExitCode:   0,
					Output:     "remote-ok token=ccpat_external_secret_12345678",
					DurationMS: 4,
				}
			}
			tail := ""
			if len(req.Argv) > 1 {
				tail = strings.Join(req.Argv[1:], " ")
			}
			return sdkadapter.ExecutionResult{
				State:      "succeeded",
				ExitCode:   0,
				Output:     "remote:" + tail,
				DurationMS: 3,
			}
		}),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	cert, pin, err := selfSignedCert()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ln, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tlsLn := tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
	server := &http.Server{Handler: handler}

	ready, _ := json.Marshal(struct {
		URL        string `json:"url"`
		SPKISHA256 string `json:"spki_sha256"`
	}{
		URL:        "https://" + ln.Addr().String(),
		SPKISHA256: pin,
	})
	fmt.Println(string(ready))

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		// Exit cleanly on signal or when parent closes stdin.
		stdinDone := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			close(stdinDone)
		}()
		select {
		case <-sigCh:
		case <-stdinDone:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()

	if err := server.Serve(tlsLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
