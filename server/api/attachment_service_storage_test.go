package api

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/usememos/memos/internal/profile"
	storepb "github.com/usememos/memos/proto/gen/store"
	"github.com/usememos/memos/store"
)

type testBlobDriver struct {
	store.Driver
	enabled bool
	writes  int
}

func (d *testBlobDriver) Close() error                          { return nil }
func (d *testBlobDriver) LocalBlobEnabled(context.Context) bool { return d.enabled }
func (d *testBlobDriver) SaveLocalBlob(_ context.Context, r io.Reader) (string, error) {
	d.writes++
	_, err := io.Copy(io.Discard, r)
	return "makers-blob:test", err
}

func TestServerlessLocalAndDatabaseStaySeparate(t *testing.T) {
	p := &profile.Profile{Serverless: true, Data: t.TempDir()}
	d := &testBlobDriver{enabled: true}
	s := store.New(d, p)
	defer s.Close()
	setting := &storepb.InstanceStorageSetting{DefaultStorageId: "local", Storages: []*storepb.Storage{
		{Id: "local", Type: storepb.StorageType_STORAGE_TYPE_LOCAL},
		{Id: "database", Type: storepb.StorageType_STORAGE_TYPE_DATABASE},
	}}
	local := &store.Attachment{}
	require.NoError(t, saveAttachmentContent(t.Context(), p, s, local, setting, strings.NewReader("one")))
	require.Equal(t, "makers-blob:test", local.Reference)
	require.Empty(t, local.Blob)
	setting.DefaultStorageId = "database"
	inline := &store.Attachment{}
	require.NoError(t, saveAttachmentContent(t.Context(), p, s, inline, setting, strings.NewReader("two")))
	require.Equal(t, []byte("two"), inline.Blob)
	require.Empty(t, inline.Reference)
	d.enabled = false
	setting.DefaultStorageId = "local"
	require.ErrorContains(t, saveAttachmentContent(t.Context(), p, s, &store.Attachment{}, setting, strings.NewReader("three")), "Makers Blob")
	require.Equal(t, 1, d.writes)
	entries, err := os.ReadDir(p.Data)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestConvertAttachmentFromStoreHidesManagedStorageReference(t *testing.T) {
	s3Attachment := &store.Attachment{
		UID:         "s3-image",
		Filename:    "image.png",
		Type:        "image/png",
		StorageType: storepb.AttachmentStorageType_S3,
		Reference:   "https://s3.example.com/presigned-secret",
	}
	require.Empty(t, convertAttachmentFromStore(s3Attachment).ExternalLink)

	externalAttachment := &store.Attachment{
		UID:         "external-image",
		Filename:    "image.png",
		Type:        "image/png",
		StorageType: storepb.AttachmentStorageType_EXTERNAL,
		Reference:   "https://cdn.example.com/image.png",
	}
	require.Equal(t, externalAttachment.Reference, convertAttachmentFromStore(externalAttachment).ExternalLink)
}

// blockingReader parks the first Read until release is closed, so a test can
// hold an upload mid-stream after its storage path has been chosen.
type blockingReader struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
	content io.Reader
}

func (r *blockingReader) Read(p []byte) (int, error) {
	r.once.Do(func() {
		close(r.started)
		<-r.release
	})
	return r.content.Read(p)
}

// Two uploads of the same filename under a template without {uuid} must not
// share a local path, even when the second one starts while the first is
// still streaming its content.
func TestSaveAttachmentContentKeepsConcurrentSameNameLocalUploadsApart(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	instanceProfile := &profile.Profile{Data: dataDir}
	setting := &storepb.InstanceStorageSetting{
		FilepathTemplate: "assets/{filename}",
		Storages:         []*storepb.Storage{{Id: "local", Type: storepb.StorageType_STORAGE_TYPE_LOCAL}},
		DefaultStorageId: "local",
	}

	slow := &blockingReader{
		started: make(chan struct{}),
		release: make(chan struct{}),
		content: strings.NewReader("first upload"),
	}
	first := &store.Attachment{UID: "first-uid", Filename: "image.png", Type: "image/png"}
	firstErr := make(chan error, 1)
	go func() {
		firstErr <- saveAttachmentContent(ctx, instanceProfile, nil, first, setting, slow)
	}()
	select {
	case <-slow.started:
	case err := <-firstErr:
		require.FailNow(t, "first upload returned before reading its content", "%v", err)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "first upload never started reading its content")
	}

	second := &store.Attachment{UID: "second-uid", Filename: "image.png", Type: "image/png"}
	require.NoError(t, saveAttachmentContent(ctx, instanceProfile, nil, second, setting, strings.NewReader("second upload")))
	close(slow.release)
	require.NoError(t, <-firstErr)

	require.NotEqual(t, first.Reference, second.Reference)
	for _, tc := range []struct {
		attachment *store.Attachment
		content    string
	}{
		{first, "first upload"},
		{second, "second upload"},
	} {
		path := filepath.FromSlash(tc.attachment.Reference)
		if !filepath.IsAbs(path) {
			path = filepath.Join(dataDir, path)
		}
		stored, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, tc.content, string(stored), tc.attachment.UID)
	}
}

func TestSaveAttachmentContentStoresRelativeReference(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	instanceProfile := &profile.Profile{Data: dataDir}

	t.Run("relative template", func(t *testing.T) {
		setting := &storepb.InstanceStorageSetting{
			FilepathTemplate: "assets/{filename}",
			Storages:         []*storepb.Storage{{Id: "local", Type: storepb.StorageType_STORAGE_TYPE_LOCAL}},
			DefaultStorageId: "local",
		}
		first := &store.Attachment{UID: "first-uid", Filename: "image.png", Type: "image/png"}
		require.NoError(t, saveAttachmentContent(ctx, instanceProfile, nil, first, setting, strings.NewReader("first")))
		require.Equal(t, "assets/image.png", first.Reference)

		second := &store.Attachment{UID: "second-uid", Filename: "image.png", Type: "image/png"}
		require.NoError(t, saveAttachmentContent(ctx, instanceProfile, nil, second, setting, strings.NewReader("second")))
		require.Equal(t, "assets/image_second-uid.png", second.Reference)
	})

	t.Run("absolute template", func(t *testing.T) {
		externalDir := t.TempDir()
		setting := &storepb.InstanceStorageSetting{
			FilepathTemplate: filepath.Join(externalDir, "{filename}"),
			Storages:         []*storepb.Storage{{Id: "local", Type: storepb.StorageType_STORAGE_TYPE_LOCAL}},
			DefaultStorageId: "local",
		}
		att := &store.Attachment{UID: "abs-uid", Filename: "doc.txt", Type: "text/plain"}
		require.NoError(t, saveAttachmentContent(ctx, instanceProfile, nil, att, setting, strings.NewReader("hello")))
		require.Equal(t, filepath.ToSlash(filepath.Join(externalDir, "doc.txt")), att.Reference)
	})
}
