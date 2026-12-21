package op

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

type archiveStorage struct {
	driver.Driver
	mount string
}

func (s archiveStorage) Config() driver.Config { return driver.Config{} }
func (s archiveStorage) GetStorage() *model.Storage {
	return &model.Storage{MountPath: s.mount, CacheExpiration: 1}
}
func (archiveStorage) Get(context.Context, string) (model.Obj, error) {
	return &model.Object{Name: "files.zip"}, nil
}
func (archiveStorage) GetArchiveMeta(_ context.Context, _ model.Obj, args model.ArchiveArgs) (model.ArchiveMeta, error) {
	if args.Password != "right" {
		return nil, errs.WrongArchivePassword
	}
	return &model.ArchiveMetaInfo{Encrypted: true}, nil
}
func (archiveStorage) ListArchive(_ context.Context, _ model.Obj, args model.ArchiveInnerArgs) ([]model.Obj, error) {
	if args.Password != "right" {
		return nil, errs.WrongArchivePassword
	}
	return []model.Obj{&model.Object{Name: "item.txt"}}, nil
}
func (archiveStorage) Extract(_ context.Context, _ model.Obj, args model.ArchiveInnerArgs) (*model.Link, error) {
	if args.Password != "right" {
		return nil, errs.WrongArchivePassword
	}
	expiry := time.Minute
	return &model.Link{URL: "https://example.invalid/item.txt", Expiration: &expiry}, nil
}

func TestArchiveCacheRequiresMatchingPassword(t *testing.T) {
	storage := archiveStorage{mount: t.TempDir()}
	ctx := t.Context()
	const path = "/files.zip"
	for _, password := range []string{"right", "", "wrong", "right"} {
		args := model.ArchiveArgs{Password: password}
		_, metaErr := GetArchiveMeta(ctx, storage, path, model.ArchiveMetaArgs{ArchiveArgs: args})
		inner := model.ArchiveInnerArgs{ArchiveArgs: args, InnerPath: "/"}
		_, listErr := ListArchive(ctx, storage, path, model.ArchiveListArgs{ArchiveInnerArgs: inner})
		inner.InnerPath = "/item.txt"
		link, _, extractErr := DriverExtract(ctx, storage, path, inner)
		if link != nil {
			_ = link.Close()
		}
		var want error
		if password != "right" {
			want = errs.WrongArchivePassword
		}
		if !errors.Is(metaErr, want) || !errors.Is(listErr, want) || !errors.Is(extractErr, want) {
			t.Fatalf("want %v, got metadata %v, list %v, extract %v", want, metaErr, listErr, extractErr)
		}
	}
}
