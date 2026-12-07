package model

import (
	"time"

	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

type ObjWrapName struct {
	ObservedAt time.Time
	Name       string
	Obj
}

type ObjFolderSize struct {
	Obj
	Size int64
}

func (o *ObjFolderSize) GetSize() int64 { return o.Size }

func (o *ObjFolderSize) Unwrap() Obj { return o.Obj }

func (o *ObjWrapName) Unwrap() Obj {
	return o.Obj
}

func (o *ObjWrapName) GetName() string {
	return o.Name
}

type Object struct {
	ID       string
	Path     string
	Name     string
	Size     int64
	Modified time.Time
	Ctime    time.Time // file create time
	IsFolder bool
	HashInfo utils.HashInfo
	ETag     string
	Mask     ObjMask
}

func (o *Object) GetETag() string { return o.ETag }

func (o *Object) GetName() string {
	return o.Name
}

func (o *Object) GetSize() int64 {
	return o.Size
}

func (o *Object) ModTime() time.Time {
	return o.Modified
}
func (o *Object) CreateTime() time.Time {
	if o.Ctime.IsZero() {
		return o.ModTime()
	}
	return o.Ctime
}

func (o *Object) IsDir() bool {
	return o.IsFolder
}

func (o *Object) GetID() string {
	return o.ID
}

func (o *Object) GetPath() string {
	return o.Path
}

func (o *Object) SetPath(path string) {
	o.Path = path
}

func (o *Object) GetHash() utils.HashInfo {
	return o.HashInfo
}

func (o *Object) GetObjMask() ObjMask {
	return o.Mask
}

type Thumbnail struct {
	Thumbnail string
}

type Url struct {
	Url string
}

func (w Url) URL() string {
	return w.Url
}

func (t Thumbnail) Thumb() string {
	return t.Thumbnail
}

type ObjThumb struct {
	Object
	Thumbnail
}

type ObjectURL struct {
	Object
	Url
}

type ObjThumbURL struct {
	Object
	Thumbnail
	Url
}

type Provider struct {
	Provider string
}

func (p Provider) GetProvider() string {
	return p.Provider
}

type ObjectProvider struct {
	Object
	Provider
}
