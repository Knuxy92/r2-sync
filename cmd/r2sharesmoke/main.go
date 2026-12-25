// Command r2sharesmoke is a smoke test against real Cloudflare R2 for the
// Share Service: it shares a single file and a folder through
// share.Service, downloads both through the presigned URLs without auth,
// revokes the single-file share, then deletes everything it created
// under Share/<id>/.
// It never prints credential values, the endpoint, the bucket, the
// account id, or a full signed URL.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"storage-cf/internal/config"
	"storage-cf/internal/customcfg"
	"storage-cf/internal/remote"
	"storage-cf/internal/share"
)

var (
	helloData = []byte("hello from r2sharesmoke fixture\n")
	aData     = []byte("proj a fixture content\n")
	bData     = []byte("proj sub b fixture content\n")
	envData   = []byte("dummy=should-never-be-shared\n")
	nodeData  = []byte("console.log('should-never-be-shared')\n")
)

var (
	urlRe = regexp.MustCompile("https?://[^ \\t\\r\\n\\\"]+")
	sigRe = regexp.MustCompile("(?i)(X-Amz-Signature|X-Amz-Credential|Signature)=[^&\\s\\\"]+")
)

// sanitize removes credential values, the endpoint host, and signed-URL
// material from s so errors are safe to print.
func sanitize(s string, cfg *config.Config) string {
	if cfg != nil {
		for _, v := range []string{cfg.SecretAccessKey, cfg.AccessKeyID, cfg.AccountID, cfg.BucketName, cfg.Endpoint(), strings.TrimPrefix(cfg.Endpoint(), "https://")} {
			if v != "" {
				s = strings.ReplaceAll(s, v, "<redacted>")
			}
		}
	}
	s = sigRe.ReplaceAllString(s, "$1=<redacted>")
	s = urlRe.ReplaceAllString(s, "<redacted-url>")
	return s
}

func hashHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeFixture(fpath string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(fpath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(fpath, data, 0o644)
}

func httpGet(ctx context.Context, client *http.Client, rawURL string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return resp.StatusCode, body, err
	}
	return resp.StatusCode, body, nil
}

func checkFolderZip(body []byte) ([]string, bool, error) {
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, false, err
	}
	var names []string
	aMatch := false
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Name == "proj/a.txt" {
			rc, err := f.Open()
			if err != nil {
				return names, false, err
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return names, false, err
			}
			aMatch = bytes.Equal(data, aData)
		}
	}
	return names, aMatch, nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func isOwnKey(key string, keys, ids []string) bool {
	for _, k := range keys {
		if key == k {
			return true
		}
	}
	for _, id := range ids {
		if id != "" && strings.HasPrefix(key, "Share/"+id+"/") {
			return true
		}
	}
	return false
}

func main() {
	os.Exit(run())
}

func run() int {
	cfg, err := config.Load(config.FindFile(".env"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), nil))
		return 1
	}

	r2, err := remote.NewR2(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
		return 1
	}

	policy, err := customcfg.ResolveShare(&customcfg.File{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
		return 1
	}
	svc := share.Service{Remote: r2, Policy: policy}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "storage-cf-sharesmoke-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
		return 1
	}
	defer os.RemoveAll(tmpDir)

	helloPath := filepath.Join(tmpDir, "hello.txt")
	projDir := filepath.Join(tmpDir, "proj")
	fixtures := []struct {
		path string
		data []byte
	}{
		{helloPath, helloData},
		{filepath.Join(projDir, "a.txt"), aData},
		{filepath.Join(projDir, "sub", "b.txt"), bData},
		{filepath.Join(projDir, ".env"), envData},
		{filepath.Join(projDir, "node_modules", "x.js"), nodeData},
	}
	for _, fx := range fixtures {
		if err := writeFixture(fx.path, fx.data); err != nil {
			fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
			return 1
		}
	}

	client := &http.Client{Timeout: 15 * time.Second}
	ok := true
	var fileRes, folderRes share.Result
	haveFile := false
	haveFolder := false

	// Check 1: share the single file and download it without auth.
	{
		res, err := svc.Share(ctx, helloPath, time.Hour, nil)
		if err != nil {
			fmt.Println("share-file: FAIL:", sanitize(err.Error(), cfg))
			ok = false
		} else {
			fileRes = res
			haveFile = true
			if res.URL == "" || !strings.HasPrefix(res.Key, "Share/") {
				fmt.Println("share-file: FAIL empty URL or key outside Share/")
				ok = false
			} else if status, body, err := httpGet(ctx, client, res.URL); err != nil {
				fmt.Println("share-file: FAIL:", sanitize(err.Error(), cfg))
				ok = false
			} else if status != http.StatusOK {
				fmt.Printf("share-file: FAIL key=%s status=%d\n", res.Key, status)
				ok = false
			} else if hashHex(body) != hashHex(helloData) {
				fmt.Printf("share-file: FAIL key=%s status=%d hash=mismatch\n", res.Key, status)
				ok = false
			} else {
				fmt.Printf("share-file: PASS key=%s status=%d hash=match\n", res.Key, status)
			}
		}
	}

	// Check 2: share the folder and download the zip without auth.
	{
		res, err := svc.Share(ctx, projDir, time.Hour, nil)
		if err != nil {
			fmt.Println("share-folder: FAIL:", sanitize(err.Error(), cfg))
			ok = false
		} else {
			folderRes = res
			haveFolder = true
			if res.URL == "" || !strings.HasPrefix(res.Key, "Share/") {
				fmt.Println("share-folder: FAIL empty URL or key outside Share/")
				ok = false
			} else if status, body, err := httpGet(ctx, client, res.URL); err != nil {
				fmt.Println("share-folder: FAIL:", sanitize(err.Error(), cfg))
				ok = false
			} else if status != http.StatusOK {
				fmt.Printf("share-folder: FAIL key=%s status=%d\n", res.Key, status)
				ok = false
			} else if names, aMatch, err := checkFolderZip(body); err != nil {
				fmt.Println("share-folder: FAIL:", sanitize(err.Error(), cfg))
				ok = false
			} else {
				sortedNames := append([]string(nil), names...)
				sort.Strings(sortedNames)
				want := []string{"proj/a.txt", "proj/sub/b.txt"}
				if !equalStrings(sortedNames, want) || !aMatch {
					fmt.Printf("share-folder: FAIL key=%s status=%d entries=%d [%s] aContentMatch=%v\n", res.Key, status, len(names), strings.Join(names, ","), aMatch)
					ok = false
				} else {
					fmt.Printf("share-folder: PASS key=%s status=%d entries=%d [%s] aContentMatch=%v\n", res.Key, status, len(names), strings.Join(names, ","), aMatch)
				}
			}
		}
	}

	// Check 3: revoke the single-file share, then the old URL must fail.
	deleter, isDeleter := any(r2).(remote.Deleter)
	if !isDeleter {
		fmt.Println("revoke: FAIL remote does not support delete")
		ok = false
	} else if !haveFile {
		fmt.Println("revoke: FAIL no single-file share to revoke")
		ok = false
	} else if !strings.HasPrefix(fileRes.Key, "Share/") {
		fmt.Println("revoke: FAIL refusing delete outside Share/")
		ok = false
	} else if err := deleter.Delete(ctx, fileRes.Key); err != nil {
		fmt.Println("revoke: FAIL:", sanitize(err.Error(), cfg))
		ok = false
	} else if status, _, err := httpGet(ctx, client, fileRes.URL); err != nil {
		fmt.Println("revoke: FAIL:", sanitize(err.Error(), cfg))
		ok = false
	} else if status == http.StatusOK {
		fmt.Printf("revoke: FAIL key=%s status=%d after delete\n", fileRes.Key, status)
		ok = false
	} else {
		fmt.Printf("revoke: PASS key=%s status=%d after delete\n", fileRes.Key, status)
	}

	// Check 4: cleanup both created shares and confirm none remain.
	var createdKeys, createdIDs []string
	if haveFile {
		createdKeys = append(createdKeys, fileRes.Key)
		createdIDs = append(createdIDs, fileRes.ID)
	}
	if haveFolder {
		createdKeys = append(createdKeys, folderRes.Key)
		createdIDs = append(createdIDs, folderRes.ID)
	}
	if !isDeleter {
		fmt.Println("cleanup: FAIL remote does not support delete")
		ok = false
	} else if len(createdKeys) == 0 {
		fmt.Println("cleanup: SKIP no shares created")
		ok = false
	} else {
		cleanupOK := true
		deleted := 0
		for _, key := range createdKeys {
			if !strings.HasPrefix(key, "Share/") {
				fmt.Println("cleanup: FAIL refusing delete outside Share/")
				cleanupOK = false
				continue
			}
			if err := deleter.Delete(ctx, key); err != nil {
				fmt.Println("cleanup: FAIL:", sanitize(err.Error(), cfg))
				cleanupOK = false
			} else {
				deleted++
			}
		}
		objs, err := r2.List(ctx, "Share/")
		if err != nil {
			fmt.Println("cleanup: FAIL:", sanitize(err.Error(), cfg))
			cleanupOK = false
		} else {
			remaining := 0
			for _, obj := range objs {
				if isOwnKey(obj.Key, createdKeys, createdIDs) {
					remaining++
				}
			}
			if remaining != 0 {
				fmt.Printf("cleanup: FAIL deleted=%d remaining=%d\n", deleted, remaining)
				cleanupOK = false
			} else if cleanupOK {
				fmt.Printf("cleanup: PASS deleted=%d remaining=0\n", deleted)
			} else {
				fmt.Printf("cleanup: FAIL deleted=%d remaining=0\n", deleted)
			}
		}
		if !cleanupOK {
			ok = false
		}
	}

	if ok {
		fmt.Println("result: PASS")
		return 0
	}
	fmt.Println("result: FAIL")
	return 1
}
