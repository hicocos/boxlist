package op

import (
	"context"
	"fmt"
	"path"

	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

// RemoveBatch works on validated, direct children of one mounted directory.
func RemoveBatch(ctx context.Context, storage driver.Driver, dir string, names []string, report func(driver.RemoveProgress)) error {
	changed := false
	defer func() {
		if changed && needHandleObjsUpdateHook() {
			go objsUpdateHook(context.WithoutCancel(ctx), storage, dir, false)
		}
	}()
	batch, ok := storage.(driver.BatchRemover)
	if !ok {
		p := driver.RemoveProgress{Total: int64(len(names))}
		var firstErr error
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			p.Current = name
			report(p)
			if err := Remove(ctx, storage, path.Join(dir, name)); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				p.Failed++
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %w", name, err)
				}
			} else {
				p.Deleted++
				changed = true
			}
			report(p)
		}
		return firstErr
	}

	// Resolve the selection in one pass. A separate Get for every name would
	// search the directory cache repeatedly or issue a HEAD per object.
	report(driver.RemoveProgress{Objects: true, Scanning: true})
	files, err := List(ctx, storage, dir, model.ListArgs{Refresh: true, SkipHook: true})
	if err != nil {
		return err
	}
	selected := make(map[string]model.Obj, len(names))
	for _, name := range names {
		selected[name] = nil
	}
	objects := make([]model.Obj, 0, len(names))
	for _, obj := range files {
		prev, wanted := selected[obj.GetName()]
		if !wanted {
			continue
		}
		if prev != nil {
			return fmt.Errorf("ambiguous deletion target %q", obj.GetName())
		}
		if model.ObjHasMask(obj, model.NoRemove|model.Temp) {
			return errs.PermissionDenied
		}
		selected[obj.GetName()] = obj
		objects = append(objects, model.UnwrapObjName(obj))
	}

	err = batch.RemoveBatch(ctx, dir, objects, func(p driver.RemoveProgress) {
		changed = !p.Scanning && p.Total > 0
		report(p)
	})
	if !changed {
		return err
	}
	// A cancellation or a partial error can leave any subtree changed.
	// Dropping the parent once also avoids quadratic slice edits.
	Cache.DeleteDirectory(storage, dir)
	Cache.InvalidateStorageDetails(storage)
	paths := make([]string, 0, len(objects))
	for _, obj := range objects {
		p := path.Join(dir, obj.GetName())
		if obj.IsDir() {
			Cache.DeleteDirectoryTree(storage, p)
		} else {
			Cache.linkCache.DeleteKey(Key(storage, p))
		}
		paths = append(paths, p)
	}
	notifyFileMutation(context.WithoutCancel(ctx), storage, paths...)
	return err
}
