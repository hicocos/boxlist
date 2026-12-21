//go:build !linux

package local

import (
	"context"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func (d *Local) listDir(ctx context.Context, fullPath, reqPath string) ([]model.Obj, error) {
	return d.listDirPortable(ctx, fullPath, reqPath)
}
