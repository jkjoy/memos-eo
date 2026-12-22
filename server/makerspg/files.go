package makerspg

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/usememos/memos/store"
)

const objectPrefix = "makers-blob:"

type files struct {
	store.Driver
	objects *blobStore
}

func (d files) LocalBlobEnabled() bool { return d.objects != nil }

func (d files) SaveLocalBlob(ctx context.Context, content io.Reader) (string, error) {
	if !d.LocalBlobEnabled() {
		return "", errors.New("Makers Blob is not configured")
	}
	data, err := io.ReadAll(io.LimitReader(content, maxBlobBytes+1))
	if err != nil {
		return "", err
	}
	key := blobDigest(data)
	if err := d.objects.put(ctx, key, data); err != nil {
		return "", err
	}
	return objectPrefix+key, nil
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
			if d.objects == nil {
				return nil, errors.New("Makers Blob is not configured")
			}
			a.Blob, err = d.objects.get(ctx, key)
			if err != nil {
				return nil, err
			}
		}
	}
	return list, nil
}
