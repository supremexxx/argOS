package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/supremexxx/argOS/core/internal/bootstrap"
	"github.com/supremexxx/argOS/core/internal/storage/sqlstore"
	"github.com/supremexxx/argOS/core/migrations"
)

func certificate(t *testing.T, dir string) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	for path, data := range map[string][]byte{certPath: certPEM, keyPath: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})} {
		if err = os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return certPath, keyPath, pool
}

func TestServerReceivesAndProcesses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	cert, key, roots := certificate(t, dir)
	path := filepath.Join(dir, "argos.db")
	args := []string{"-engine", "sqlite3", "-sqlite-path", path, "-tls-cert", cert, "-tls-key", key, "-management-listen", "127.0.0.1:0", "-ingest-listen", "127.0.0.1:0", "-metrics-listen", "127.0.0.1:0"}
	environment := func(string) string { return "" }
	var checked strings.Builder
	if err := run(ctx, append(args, "-check"), environment, &checked, io.Discard); err != nil || checked.String() != "configuration ok\n" {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("check created the database")
	}
	for _, invalid := range [][]string{{"-metrics-listen", "0.0.0.0:0"}, {"-trusted-proxies", "0.0.0.0/0"}, {"-privacy-catalog", cert}, {"-sdk-config", cert}, {"-sdk-config", filepath.Join(dir, "missing.json")}, {"-ingest-origins", "*"}, {"-management-origin", "http://x"}, {"-tls-key", cert}} {
		if err := run(ctx, append(append(args, "-check"), invalid...), environment, io.Discard, io.Discard); err == nil {
			t.Fatal("accepted", invalid)
		}
	}

	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := run(ctx, args, environment, writer, io.Discard)
		writer.CloseWithError(err)
		done <- err
	}()
	line, err := bufio.NewReader(reader).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var addresses bootstrap.Addresses
	if err = json.Unmarshal(line, &addresses); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("database permissions", err)
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err = db.QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&version); err != nil || version != migrations.Latest {
		t.Fatal(version, err)
	}
	provisioner, err := sqlstore.NewProvisioner(db, "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	instance, err := provisioner.Initialize(ctx, sqlstore.InstanceSpec{Organization: "Example", Project: "mobile", Environment: "production", Owner: "owner@example.test"}, "local-uid:1")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := sqlstore.NewCollectionKeys(db)
	if err != nil {
		t.Fatal(err)
	}
	created, err := keys.Create(ctx, instance.Project, instance.Environment, "local-uid:1", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}
	envelope, err := os.ReadFile("../../../protocol/fixtures/v1/valid-error-envelope.json")
	if err != nil {
		t.Fatal(err)
	}
	send := func(secret string) (int, string) {
		request, err := http.NewRequest("POST", "https://"+addresses.Ingestion+"/api/ingest/v1/envelopes", strings.NewReader(string(envelope)))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+secret)
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	if status, _ := send("argos_ingest_wrong"); status != http.StatusUnauthorized {
		t.Fatal(status)
	}
	if status, body := send(created.Secret); status != http.StatusOK || !strings.Contains(body, `"status":"accepted","durable":true`) {
		t.Fatal(status, body)
	}
	if _, body := send(created.Secret); !strings.Contains(body, `"status":"duplicate"`) {
		t.Fatal(body)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		var issues, processed int
		if err = db.QueryRow("SELECT (SELECT COUNT(*) FROM issues),(SELECT COUNT(*) FROM events WHERE processed_at IS NOT NULL)").Scan(&issues, &processed); err != nil {
			t.Fatal(err)
		}
		if issues == 1 && processed == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("event not processed")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// A client that offers HTTP/2 is answered with HTTP/1.1.
	modern := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}}
	for _, address := range []string{addresses.Ingestion, addresses.Management} {
		response, err := modern.Get("https://" + address + "/health/live")
		if err != nil || response.ProtoMajor != 1 {
			t.Fatal("protocol", err)
		}
		response.Body.Close()
	}
	if response, err := client.Get("https://" + addresses.Management + "/health/ready"); err != nil || response.StatusCode != http.StatusOK {
		t.Fatal("management", err)
	}
	response, err := http.Get("http://" + addresses.Metrics + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	for _, line := range []string{`argos_ingested_events_total{status="accepted"} 1`, `argos_ingested_events_total{status="duplicate"} 1`, `argos_jobs{state="succeeded"} 1`, `argos_http_requests_total{surface="ingestion",status="4xx"} 1`} {
		if !strings.Contains(string(body), line) {
			t.Fatal(line, string(body))
		}
	}
	cancel()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("shutdown")
	}
}
