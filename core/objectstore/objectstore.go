package objectstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"agentos/core/config"
	"agentos/shared/sign"
)

type Store interface {
	Put(ctx context.Context, data []byte) (string, error)
	Get(ctx context.Context, digest string) ([]byte, error)
	Exists(ctx context.Context, digest string) (bool, error)
	Delete(ctx context.Context, digest string) error
	List(ctx context.Context) ([]string, error)
}

func Open(cfg config.ObjectStoreConfig) (Store, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Driver)) {
	case "", "file":
		if strings.TrimSpace(cfg.Dir) == "" {
			return nil, errors.New("objectstore: file driver requires dir")
		}
		return &fileStore{root: cfg.Dir}, nil
	case "s3":
		endpoint := strings.TrimSpace(cfg.Endpoint)
		bucket := strings.TrimSpace(cfg.Bucket)
		if endpoint == "" || bucket == "" {
			return nil, errors.New("objectstore: s3 driver requires endpoint and bucket")
		}
		access := os.Getenv(strings.TrimSpace(cfg.AccessKeyEnv))
		secret := os.Getenv(strings.TrimSpace(cfg.SecretKeyEnv))
		if access == "" || secret == "" {
			return nil, fmt.Errorf("objectstore: s3 credentials missing in env %s/%s", cfg.AccessKeyEnv, cfg.SecretKeyEnv)
		}
		client, err := minio.New(endpoint, &minio.Options{
			Creds:        credentials.NewStaticV4(access, secret, ""),
			Secure:       cfg.UseSSL,
			Region:       cfg.Region,
			BucketLookup: minio.BucketLookupPath,
		})
		if err != nil {
			return nil, fmt.Errorf("objectstore: s3 client: %w", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		exists, err := client.BucketExists(ctx, bucket)
		if err != nil {
			return nil, fmt.Errorf("objectstore: s3 bucket check: %w", err)
		}
		if !exists {
			if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{Region: cfg.Region}); err != nil {
				return nil, fmt.Errorf("objectstore: s3 make bucket: %w", err)
			}
		}
		return &s3Store{client: client, bucket: bucket, prefix: strings.TrimSpace(cfg.Prefix)}, nil
	default:
		return nil, fmt.Errorf("objectstore: unsupported driver %q", cfg.Driver)
	}
}

func digestHex(digest string) (string, error) {
	d := strings.TrimSpace(digest)
	if !strings.HasPrefix(d, "sha256:") || len(d) != len("sha256:")+64 {
		return "", fmt.Errorf("objectstore: invalid digest %q", digest)
	}
	h := strings.TrimPrefix(d, "sha256:")
	for i := 0; i < len(h); i++ {
		c := h[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			continue
		}
		return "", fmt.Errorf("objectstore: invalid digest %q", digest)
	}
	return h, nil
}

func objectKey(prefix, digest string) (string, error) {
	h, err := digestHex(digest)
	if err != nil {
		return "", err
	}
	p := strings.Trim(prefix, "/")
	if p == "" {
		return "sha256/" + h, nil
	}
	return p + "/sha256/" + h, nil
}

type fileStore struct {
	root string
}

func (f *fileStore) path(digest string) (string, error) {
	key, err := objectKey("", digest)
	if err != nil {
		return "", err
	}
	return filepath.Join(f.root, filepath.FromSlash(key)), nil
}

func (f *fileStore) Put(ctx context.Context, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	digest := sign.DigestBytes(data)
	path, err := f.path(digest)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	tmp := path + ".tmp-" + fmt.Sprintf("%d", os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return digest, nil
}

func (f *fileStore) Get(ctx context.Context, digest string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := f.path(digest)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if sign.DigestBytes(raw) != strings.TrimSpace(digest) {
		return nil, fmt.Errorf("objectstore: digest mismatch for %s", digest)
	}
	return raw, nil
}

func (f *fileStore) Exists(ctx context.Context, digest string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	path, err := f.path(digest)
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(path); err == nil {
		return true, nil
	} else if os.IsNotExist(err) {
		return false, nil
	} else {
		return false, err
	}
}

func (f *fileStore) Delete(ctx context.Context, digest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := f.path(digest)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (f *fileStore) List(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	base := filepath.Join(f.root, "sha256")
	entries, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".tmp-") {
			continue
		}
		if len(name) == 64 {
			out = append(out, "sha256:"+name)
		}
	}
	return out, nil
}

type s3Store struct {
	client *minio.Client
	bucket string
	prefix string
}

func (s *s3Store) Put(ctx context.Context, data []byte) (string, error) {
	digest := sign.DigestBytes(data)
	key, err := objectKey(s.prefix, digest)
	if err != nil {
		return "", err
	}
	_, err = s.client.PutObject(ctx, s.bucket, key, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{ContentType: "application/octet-stream"})
	if err != nil {
		return "", fmt.Errorf("objectstore: s3 put: %w", err)
	}
	return digest, nil
}

func (s *s3Store) Get(ctx context.Context, digest string) ([]byte, error) {
	key, err := objectKey(s.prefix, digest)
	if err != nil {
		return nil, err
	}
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, fmt.Errorf("objectstore: s3 get: %w", err)
	}
	defer obj.Close()
	raw, err := io.ReadAll(io.LimitReader(obj, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("objectstore: s3 read: %w", err)
	}
	if sign.DigestBytes(raw) != strings.TrimSpace(digest) {
		return nil, fmt.Errorf("objectstore: digest mismatch for %s", digest)
	}
	return raw, nil
}

func (s *s3Store) Exists(ctx context.Context, digest string) (bool, error) {
	key, err := objectKey(s.prefix, digest)
	if err != nil {
		return false, err
	}
	_, err = s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		resp := minio.ToErrorResponse(err)
		if resp.Code == "NoSuchKey" || resp.Code == "NotFound" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *s3Store) Delete(ctx context.Context, digest string) error {
	key, err := objectKey(s.prefix, digest)
	if err != nil {
		return err
	}
	return s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
}

func (s *s3Store) List(ctx context.Context) ([]string, error) {
	prefix := strings.Trim(s.prefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	prefix += "sha256/"
	out := []string{}
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		name := strings.TrimPrefix(obj.Key, prefix)
		if len(name) == 64 {
			out = append(out, "sha256:"+name)
		}
	}
	return out, nil
}
