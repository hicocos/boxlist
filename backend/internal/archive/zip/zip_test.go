package zip

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/KirCute/zip"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
)

func TestEncryptedZip(t *testing.T) {
	const name = "nested/test +&%.txt"
	const password = "a+#/b %="
	const payload = "archive content"
	for _, tc := range []struct {
		name       string
		encryption zip.EncryptionMethod
	}{
		{"traditional", zip.StandardEncryption},
		{"AES", zip.AES256Encryption},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			w := zip.NewWriter(&b)
			entry, err := w.Encrypt(name, password, tc.encryption)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(entry, payload); err != nil {
				t.Fatal(err)
			}
			if err = w.Close(); err != nil {
				t.Fatal(err)
			}
			reader := func() []*stream.SeekableStream {
				s, err := stream.NewSeekableStream(&stream.FileStream{
					Ctx: t.Context(), Reader: bytes.NewReader(b.Bytes()), Obj: &model.Object{Name: "files.zip", Size: int64(b.Len())},
				}, nil)
				if err != nil {
					t.Fatal(err)
				}
				return []*stream.SeekableStream{s}
			}
			z := Zip{}
			for _, pass := range []string{"", "wrong", password} {
				args := model.ArchiveArgs{Password: pass}
				meta, err := z.GetMeta(reader(), args)
				list, listErr := z.List(reader(), model.ArchiveInnerArgs{ArchiveArgs: args, InnerPath: "/"})
				r, _, readErr := z.Extract(reader(), model.ArchiveInnerArgs{ArchiveArgs: args, InnerPath: "/" + name})
				if r != nil {
					defer r.Close()
				}
				if pass != password {
					if !errors.Is(err, errs.WrongArchivePassword) || !errors.Is(listErr, errs.WrongArchivePassword) || !errors.Is(readErr, errs.WrongArchivePassword) || r != nil {
						t.Errorf("wrong password accepted or misreported, meta %v, list %v, extract %v", err, listErr, readErr)
					}
					continue
				}
				if err != nil || !meta.IsEncrypted() || listErr != nil || len(list) != 1 || list[0].GetName() != "nested" || readErr != nil {
					t.Fatalf("valid password rejected, meta %v, list %v, extract %v", err, listErr, readErr)
				}
				out, err := io.ReadAll(r)
				if err != nil || string(out) != payload {
					t.Errorf("bad extracted content %q (%v)", out, err)
				}
			}
		})
	}
}

func TestZipPartNames(t *testing.T) {
	z := Zip{}
	ext := z.AcceptedMultipartExtensions()
	parts := []model.Obj{
		&model.Object{Name: "photos.z02"},
		&model.Object{Name: "photos-summer.z01"},
		&model.Object{Name: "photos.zip.002"},
		&model.Object{Name: "photos.zip.001"},
		&model.Object{Name: "photos.Z01"},
		&model.Object{Name: "photos.z03", IsFolder: true},
		&model.Object{Name: "other.z04"},
	}
	names, err := ext[".zip"].PartNames("photos", parts)
	if err != nil || len(names) != 2 || names[0] != "photos.Z01" || names[1] != "photos.z02" {
		t.Fatalf("matching parts: %v, %v", names, err)
	}
	names, err = ext[".zip.001"].PartNames("photos", parts)
	if err != nil || len(names) != 1 || names[0] != "photos.zip.002" {
		t.Fatalf("split parts: %v, %v", names, err)
	}
	names, err = ext[".zip"].PartNames("photo", parts)
	if err != nil || len(names) != 0 {
		t.Fatalf("unrelated split archive selected: %v, %v", names, err)
	}
	for _, part := range []string{"photos.z1", "photos.z05", "photos.z1000000000"} {
		if _, err := ext[".zip"].PartNames("photos", append(parts, &model.Object{Name: part})); err == nil {
			t.Fatalf("duplicate or missing part accepted: %s", part)
		}
	}
}
