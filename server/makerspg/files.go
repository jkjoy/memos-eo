package makerspg

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/usememos/memos/store"
)

const objectPrefix = "makers-blob:"

var errBlobOrigin = errors.New("Makers Blob requires a valid EdgeOne site domain")

type files struct {
	store.Driver
	objects *blobStore
}

// A health check can warm the instance before any request from the site.
func (d files) LocalBlobEnabled(ctx context.Context) bool {
	if d.objects == nil || d.objects.signingKey == nil {
		return d.objects != nil
	}
	origin, _ := ctx.Value(blobOriginKey{}).(blobOrigin)
	return origin.host != ""
}

func (d files) SaveLocalBlob(ctx context.Context, content io.Reader) (string, error) {
	if !d.LocalBlobEnabled(ctx) {
		return "", errBlobOrigin
	}
	data, err := io.ReadAll(io.LimitReader(content, maxBlobBytes+1))
	if err != nil {
		return "", err
	}
	key := blobDigest(data)
	if err := d.objects.put(ctx, key, data); err != nil {
		return "", err
	}
	return objectPrefix + key, nil
}

func (d files) ListAttachments(ctx context.Context, f *store.FindAttachment) ([]*store.Attachment, error) {
	list, err := d.Driver.ListAttachments(ctx, f)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		key, ok := strings.CutPrefix(a.Reference, objectPrefix)
		if !ok {
			continue
		}
		a.Reference = ""
		if f.GetBlob {
			if !d.LocalBlobEnabled(ctx) {
				return nil, errBlobOrigin
			}
			a.Blob, err = d.objects.get(ctx, key)
			if err != nil {
				return nil, err
			}
		}
	}
	return list, nil
}
