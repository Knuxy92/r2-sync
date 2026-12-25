// Command r2smoke is a throwaway smoke test against real Cloudflare R2.
// It pushes three fixture files under a unique TestSmoke/ prefix, pushes
// again (expecting zero uploads), pulls into an empty temp dir, compares
// bytes and SHA-256 per file, then deletes its own test objects.
// It never prints bucket, endpoint, account id, or credential values.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"storage-cf/internal/config"
	"storage-cf/internal/localtree"
	"storage-cf/internal/remote"
	"storage-cf/internal/syncengine"
)

type fixture struct {
	rel  string
	data []byte
}

var fixtures = []fixture{
	{rel: "hello.txt", data: []byte("hello from r2smoke fixture one\n")},
	{rel: "sub/nested.txt", data: []byte("nested fixture content two\n")},
	{rel: "bin/data.bin", data: []byte{0x00, 0xff, 0x01, 0xfe, 0x10, 0x80, 0x7f, 0x42, 0x00, 0x01}},
}

var (
	urlRe = regexp.MustCompile("https?://[^ \t\r\n\"]+")
	sigRe = regexp.MustCompile("(?i)(X-Amz-Signature|X-Amz-Credential|Signature)=[^&\\s\"]+")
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

func main() {
	os.Exit(run())
}

func run() int {
	cfg, err := config.Load(".env")
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), nil))
		return 1
	}

	prefix := "TestSmoke/" + time.Now().UTC().Format("20060102T150405Z") + "/"
	fmt.Println("prefix:", prefix)
	if !strings.HasPrefix(prefix, "TestSmoke/") {
		fmt.Fprintln(os.Stderr, "error: refusing to run outside TestSmoke/ prefix")
		return 1
	}

	ok := true
	pushed := false

	r2, err := remote.NewR2(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
		return 1
	}
	syncer := syncengine.NewSyncer(r2)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	srcDir, err := os.MkdirTemp("", "storage-cf-smoke-src-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
		return 1
	}
	defer os.RemoveAll(srcDir)

	destDir, err := os.MkdirTemp("", "storage-cf-smoke-dest-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
		return 1
	}
	defer os.RemoveAll(destDir)

	// Fixtures.
	for _, fx := range fixtures {
		full := filepath.Join(srcDir, filepath.FromSlash(fx.rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
			return 1
		}
		if err := os.WriteFile(full, fx.data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "error:", sanitize(err.Error(), cfg))
			return 1
		}
	}

	srcRoot := config.Root{Name: "smoke", LocalPath: srcDir, RemotePrefix: prefix}

	// Step 1: first push.
	if ok {
		entries, err := localtree.Scan(srcRoot)
		if err != nil {
			fmt.Println("push1: FAIL scan:", sanitize(err.Error(), cfg))
			ok = false
		} else if len(entries) != len(fixtures) {
			fmt.Printf("push1: FAIL scanned %d entries, want %d\n", len(entries), len(fixtures))
			ok = false
		} else {
			plan, err := syncer.Diff(ctx, srcRoot, entries)
			if err != nil {
				fmt.Println("push1: FAIL diff:", sanitize(err.Error(), cfg))
				ok = false
			} else {
				pushed = true
				res, err := syncer.Push(ctx, plan)
				if err != nil {
					fmt.Println("push1: FAIL:", sanitize(err.Error(), cfg))
					ok = false
				} else if res.Uploaded != len(fixtures) {
					fmt.Printf("push1: FAIL uploaded=%d want %d\n", res.Uploaded, len(fixtures))
					ok = false
				} else {
					fmt.Printf("push1: PASS uploaded=%d\n", res.Uploaded)
				}
			}
		}
	}

	// Step 2: second push must upload nothing.
	if ok {
		entries, err := localtree.Scan(srcRoot)
		if err != nil {
			fmt.Println("push2: FAIL scan:", sanitize(err.Error(), cfg))
			ok = false
		} else {
			plan, err := syncer.Diff(ctx, srcRoot, entries)
			if err != nil {
				fmt.Println("push2: FAIL diff:", sanitize(err.Error(), cfg))
				ok = false
			} else if res, err := syncer.Push(ctx, plan); err != nil {
				fmt.Println("push2: FAIL:", sanitize(err.Error(), cfg))
				ok = false
			} else if res.Uploaded != 0 {
				fmt.Printf("push2: FAIL uploaded=%d want 0\n", res.Uploaded)
				ok = false
			} else {
				fmt.Println("push2: PASS uploaded=0")
			}
		}
	}

	// Step 3: pull into the empty second temp dir.
	if ok {
		destRoot := config.Root{Name: "smoke-pull", LocalPath: destDir, RemotePrefix: prefix}
		entries, err := localtree.Scan(destRoot)
		if err != nil {
			fmt.Println("pull: FAIL scan:", sanitize(err.Error(), cfg))
			ok = false
		} else if len(entries) != 0 {
			fmt.Printf("pull: FAIL dest not empty (%d entries)\n", len(entries))
			ok = false
		} else if plan, err := syncer.Diff(ctx, destRoot, entries); err != nil {
			fmt.Println("pull: FAIL diff:", sanitize(err.Error(), cfg))
			ok = false
		} else if res, err := syncer.Pull(ctx, plan); err != nil {
			fmt.Println("pull: FAIL:", sanitize(err.Error(), cfg))
			ok = false
		} else if res.Downloaded != len(fixtures) || res.Written != len(fixtures) {
			fmt.Printf("pull: FAIL downloaded=%d written=%d want %d/%d\n", res.Downloaded, res.Written, len(fixtures), len(fixtures))
			ok = false
		} else {
			fmt.Printf("pull: PASS downloaded=%d written=%d\n", res.Downloaded, res.Written)
		}
	}

	// Step 4: compare bytes and SHA-256 of every fixture.
	if ok {
		matched := 0
		for _, fx := range fixtures {
			srcData, srcErr := os.ReadFile(filepath.Join(srcDir, filepath.FromSlash(fx.rel)))
			destData, destErr := os.ReadFile(filepath.Join(destDir, filepath.FromSlash(fx.rel)))
			if srcErr != nil || destErr != nil {
				fmt.Printf("verify %s: FAIL read error\n", fx.rel)
				continue
			}
			if string(srcData) == string(destData) && hashHex(srcData) == hashHex(destData) && hashHex(srcData) == hashHex(fx.data) {
				fmt.Printf("verify %s: PASS hash match\n", fx.rel)
				matched++
			} else {
				fmt.Printf("verify %s: FAIL content/hash mismatch\n", fx.rel)
			}
		}
		if matched != len(fixtures) {
			fmt.Printf("verify: FAIL %d/%d files match\n", matched, len(fixtures))
			ok = false
		} else {
			fmt.Printf("verify: PASS %d/%d files match\n", matched, len(fixtures))
		}
	}

	if ok {
		fmt.Println("result: PASS")
	} else {
		fmt.Println("result: FAIL")
	}

	// Cleanup of our own test objects only. A cleanup failure does not
	// change the smoke result.
	if pushed {
		removed, remaining, err := cleanup(ctx, cfg, prefix)
		if err != nil {
			fmt.Printf("cleanup: FAIL prefix=%s err=%s\n", prefix, sanitize(err.Error(), cfg))
		} else if remaining != 0 {
			fmt.Printf("cleanup: FAIL prefix=%s removed=%d remaining=%d\n", prefix, removed, remaining)
		} else {
			fmt.Printf("cleanup: PASS removed=%d remaining=0\n", removed)
		}
	} else {
		fmt.Println("cleanup: SKIP nothing pushed")
	}

	if ok {
		return 0
	}
	return 1
}

// cleanup deletes every object under prefix (our own TestSmoke/ run) via a
// direct minio client, then lists the prefix again to confirm it is empty.
func cleanup(ctx context.Context, cfg *config.Config, prefix string) (removed int, remaining int, err error) {
	if !strings.HasPrefix(prefix, "TestSmoke/") {
		return 0, 0, fmt.Errorf("refusing cleanup outside TestSmoke/ prefix")
	}
	endpoint := strings.TrimPrefix(cfg.Endpoint(), "https://")
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		Secure: true,
		Region: "auto",
	})
	if err != nil {
		return 0, 0, fmt.Errorf("cleanup client: %w", err)
	}

	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	listCh := client.ListObjects(cctx, cfg.BucketName, minio.ListObjectsOptions{Prefix: prefix, Recursive: true})
	objCh := make(chan minio.ObjectInfo)
	done := make(chan struct{})
	var listErr error
	var count int
	go func() {
		defer close(objCh)
		defer close(done)
		for info := range listCh {
			if info.Err != nil {
				if listErr == nil {
					listErr = info.Err
				}
				continue
			}
			if !strings.HasPrefix(info.Key, prefix) {
				continue
			}
			count++
			objCh <- info
		}
	}()

	var removeErr error
	for rerr := range client.RemoveObjects(cctx, cfg.BucketName, objCh, minio.RemoveObjectsOptions{}) {
		if rerr.Err != nil && removeErr == nil {
			removeErr = rerr.Err
		}
	}
	<-done
	removed = count
	if listErr != nil {
		return removed, -1, fmt.Errorf("cleanup list prefix: %w", listErr)
	}
	if removeErr != nil {
		return removed, -1, fmt.Errorf("cleanup remove: %w", removeErr)
	}

	// Confirm the prefix is empty.
	confirmCh := client.ListObjects(cctx, cfg.BucketName, minio.ListObjectsOptions{Prefix: prefix, Recursive: true})
	for info := range confirmCh {
		if info.Err != nil {
			return removed, -1, fmt.Errorf("cleanup confirm list: %w", info.Err)
		}
		if strings.HasPrefix(info.Key, prefix) {
			remaining++
		}
	}
	return removed, remaining, nil
}
