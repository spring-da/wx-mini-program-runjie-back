package storage

import (
	"context"
	"errors"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	"io"
	"os"
	"path/filepath"
	"runjie-sofa-interface/internal/config"
	"strings"
	"time"
)

type Storage interface {
	Put(context.Context, string, string, io.Reader) error
	Delete(context.Context, string) error
	Open(context.Context, string) (io.ReadCloser, error)
	OpenPreview(context.Context, string) (io.ReadCloser, string, error)
	SignedURL(context.Context, string, bool) (string, error)
}
type Local struct{ Root string }

func (l Local) path(key string) (string, error) {
	if strings.Contains(key, "..") || filepath.IsAbs(key) || strings.Contains(key, "\\") {
		return "", errors.New("invalid object key")
	}
	return filepath.Join(l.Root, filepath.FromSlash(key)), nil
}
func (l Local) Put(_ context.Context, key, _ string, r io.Reader) error {
	p, e := l.path(key)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	f, e := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = io.Copy(f, r)
	ce := f.Close()
	if e != nil {
		os.Remove(p)
		return e
	}
	return ce
}
func (l Local) Delete(_ context.Context, key string) error {
	p, e := l.path(key)
	if e != nil {
		return e
	}
	return os.Remove(p)
}
func (l Local) Open(_ context.Context, key string) (io.ReadCloser, error) {
	p, e := l.path(key)
	if e != nil {
		return nil, e
	}
	return os.Open(p)
}
func (l Local) SignedURL(context.Context, string, bool) (string, error) { return "", nil }
func (l Local) OpenPreview(ctx context.Context, key string) (io.ReadCloser, string, error) {
	file, err := l.Open(ctx, key)
	return file, "", err
}

type OSS struct {
	client *oss.Client
	bucket string
}

func (o OSS) Put(ctx context.Context, key, mime string, r io.Reader) error {
	// Consultation photos must stay private even when a shared bucket defaults
	// to public-read. Do not inherit the bucket's object ACL.
	_, e := o.client.PutObject(ctx, &oss.PutObjectRequest{Bucket: oss.Ptr(o.bucket), Key: oss.Ptr(key), ContentType: oss.Ptr(mime), Body: r, Acl: oss.ObjectACLPrivate})
	return e
}
func (o OSS) Delete(ctx context.Context, key string) error {
	_, e := o.client.DeleteObject(ctx, &oss.DeleteObjectRequest{Bucket: oss.Ptr(o.bucket), Key: oss.Ptr(key)})
	return e
}
func (o OSS) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	r, e := o.client.GetObject(ctx, &oss.GetObjectRequest{Bucket: oss.Ptr(o.bucket), Key: oss.Ptr(key)})
	if e != nil {
		return nil, e
	}
	return r.Body, nil
}
func (o OSS) OpenPreview(ctx context.Context, key string) (io.ReadCloser, string, error) {
	request := &oss.GetObjectRequest{
		Bucket: oss.Ptr(o.bucket), Key: oss.Ptr(key),
		Process: oss.Ptr("image/resize,w_600,limit_1/quality,q_85/format,jpg"),
	}
	result, err := o.client.GetObject(ctx, request)
	if err != nil {
		return nil, "", err
	}
	return result.Body, "image/jpeg", nil
}
func (o OSS) SignedURL(ctx context.Context, key string, thumbnail bool) (string, error) {
	request := &oss.GetObjectRequest{Bucket: oss.Ptr(o.bucket), Key: oss.Ptr(key)}
	if thumbnail {
		request.Process = oss.Ptr("image/resize,w_600,limit_1/quality,q_85")
	}
	r, e := o.client.Presign(ctx, request, func(p *oss.PresignOptions) { p.Expires = 15 * time.Minute })
	if e != nil {
		return "", e
	}
	return r.URL, nil
}
func New(c config.Config) Storage {
	if c.Storage == "oss" {
		cfg := oss.LoadDefaultConfig().WithRegion(c.OSSRegion).WithCredentialsProvider(credentials.NewStaticCredentialsProvider(c.OSSKeyID, c.OSSSecret))
		if c.OSSEndpoint != "" {
			cfg = cfg.WithEndpoint(c.OSSEndpoint)
		}
		return OSS{oss.NewClient(cfg), c.OSSBucket}
	}
	return Local{c.LocalDir}
}
