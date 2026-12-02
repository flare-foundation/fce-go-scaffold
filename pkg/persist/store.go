package persist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// MaxRecord caps a stored record: an operation, up to a direct action's 5 MiB,
// plus its encryption and header.
const MaxRecord = 6 << 20

var (
	errStoreURL    = errors.New("not an https URL with a host and nothing after the path")
	errStoreStatus = errors.New("unexpected status")
	errTooLarge    = errors.New("record over MaxRecord")
	errWrongRecord = errors.New("record doesn't hash to its id")
)

// Store keeps the log's records by id, the keccak256 of the record, so it can't
// change a record without changing its id. It is untrusted: it can lose,
// withhold or serve an old record, never forge one.
type Store interface {
	// Put stores blob under id; storing the same blob again succeeds.
	Put(ctx context.Context, id common.Hash, blob []byte) error
	// Get returns the record stored under id, checked against it.
	Get(ctx context.Context, id common.Hash) ([]byte, error)
}

// httpStore is a Store over https: PUT {base}/{id} stores, GET {base}/{id}
// fetches, id as 0x-prefixed hex.
type httpStore struct {
	base   string
	client *http.Client
}

var _ Store = &httpStore{}

// newHTTPStore returns the store at raw, which must be https: the operator runs
// the network, so the answers are checked against TLS and the ids alone.
func newHTTPStore(raw string, client *http.Client) (*httpStore, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errStoreURL
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, errStoreURL
	}
	return &httpStore{base: strings.TrimSuffix(u.String(), "/"), client: client}, nil
}

func (s *httpStore) Put(ctx context.Context, id common.Hash, blob []byte) error {
	if len(blob) > MaxRecord {
		return errTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.base+"/"+id.Hex(), bytes.NewReader(blob))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()                              //nolint:errcheck // read-only body
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096)) //nolint:errcheck,gosec // drained only to reuse the connection
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("%w %d", errStoreStatus, res.StatusCode)
	}
	return nil
}

func (s *httpStore) Get(ctx context.Context, id common.Hash) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/"+id.Hex(), nil)
	if err != nil {
		return nil, err
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close() //nolint:errcheck // read-only body
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w %d", errStoreStatus, res.StatusCode)
	}
	blob, err := io.ReadAll(io.LimitReader(res.Body, MaxRecord+1))
	if err != nil {
		return nil, err
	}
	if len(blob) > MaxRecord {
		return nil, errTooLarge
	}
	if crypto.Keccak256Hash(blob) != id {
		return nil, errWrongRecord
	}
	return blob, nil
}

// newClient returns the store's client over rt. It follows no redirect, so the
// store can't send the TEE to another host, or off TLS.
func newClient(rt http.RoundTripper) *http.Client {
	return &http.Client{
		Transport:     rt,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
