package model

import (
	"cmp"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/pkg/http_range"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/dlclark/regexp2"
	"github.com/maruel/natural"
)

type ObjUnwrap interface {
	Unwrap() Obj
}

type ObjDisplayName interface {
	GetDisplayName() string
}

type Obj interface {
	GetSize() int64
	GetName() string
	ModTime() time.Time
	CreateTime() time.Time
	IsDir() bool
	GetHash() utils.HashInfo

	// The internal information of the driver.
	// If you want to use it, please understand what it means
	GetID() string
	GetPath() string
}

// FileStreamer ->check FileStream for more comments
type FileStreamer interface {
	io.Reader
	utils.ClosersIF
	Obj
	GetMimetype() string
	NeedStore() bool
	IsForceStreamUpload() bool
	GetExist() Obj
	SetExist(Obj)
	// for a non-seekable Stream, RangeRead supports peeking some data, and CacheFullAndWriter still works
	RangeRead(http_range.Range) (io.Reader, error)
	// for a non-seekable Stream, if Read is called, this function won't work.
	// caches the full Stream and writes it to writer (if provided, even if the stream is already cached).
	CacheFullAndWriter(up *UpdateProgress, writer io.Writer) (File, error)
	// if the Stream is not a File and is not cached, returns nil.
	GetFile() File
}

type UpdateProgress func(percentage float64)

func UpdateProgressWithRange(inner UpdateProgress, start, end float64) UpdateProgress {
	return func(p float64) {
		if p < 0 {
			p = 0
		}
		if p > 100 {
			p = 100
		}
		scaled := start + (end-start)*(p/100.0)
		inner(scaled)
	}
}

type URL interface {
	URL() string
}

type Thumb interface {
	Thumb() string
}

type SetPath interface {
	SetPath(path string)
}

type ObjWithProvider interface {
	GetProvider() string
}

func SortFiles(objs []Obj, orderBy, orderDirection string) {
	desc := strings.EqualFold(orderDirection, "desc")
	switch orderBy {
	case "name":
		slices.SortFunc(objs, func(a, b Obj) int {
			if desc {
				a, b = b, a
			}
			return natural.Compare(a.GetName(), b.GetName())
		})
	case "size":
		slices.SortStableFunc(objs, func(a, b Obj) int {
			if desc {
				a, b = b, a
			}
			return cmp.Compare(a.GetSize(), b.GetSize())
		})
	case "modified":
		slices.SortStableFunc(objs, func(a, b Obj) int {
			if desc {
				a, b = b, a
			}
			return a.ModTime().Compare(b.ModTime())
		})
	}
}

func ExtractFolder(objs []Obj, extractFolder string) {
	if extractFolder == "" {
		return
	}
	front := extractFolder == "front"
	sort.SliceStable(objs, func(i, j int) bool {
		if objs[i].IsDir() || objs[j].IsDir() {
			if !objs[i].IsDir() {
				return !front
			}
			if !objs[j].IsDir() {
				return front
			}
		}
		return false
	})
}

func WrapObjName(obj Obj) Obj {
	name := obj.GetName()
	if displayName, ok := obj.(ObjDisplayName); ok {
		name = displayName.GetDisplayName()
	}
	return &ObjWrapName{Name: utils.MappingName(name), Obj: obj}
}

func WrapObjsName(objs []Obj) {
	for i := range objs {
		objs[i] = WrapObjName(objs[i])
	}
}

func UnwrapObjName(obj Obj) Obj {
	if n, ok := obj.(*ObjWrapName); ok {
		return n.Obj
	}
	return obj
}

func GetThumb(obj Obj) (thumb string, ok bool) {
	for {
		switch o := obj.(type) {
		case Thumb:
			return o.Thumb(), true
		case ObjUnwrap:
			obj = o.Unwrap()
		default:
			return
		}
	}
}

func GetUrl(obj Obj) (url string, ok bool) {
	for {
		switch o := obj.(type) {
		case URL:
			return o.URL(), true
		case ObjUnwrap:
			obj = o.Unwrap()
		default:
			return
		}
	}
}

func GetProvider(obj Obj) (string, bool) {
	for {
		switch o := obj.(type) {
		case ObjWithProvider:
			return o.GetProvider(), true
		case ObjUnwrap:
			obj = o.Unwrap()
		default:
			return "unknown", false
		}
	}
}

// Merge
func NewObjMerge() *ObjMerge {
	return &ObjMerge{}
}

type ObjMerge struct {
	regs []*regexp2.Regexp
	set  map[string]struct{}
}

func (om *ObjMerge) Merge(objs []Obj, objs_ ...Obj) []Obj {
	if om.set == nil {
		om.set = make(map[string]struct{}, len(objs)+len(objs_))
	}
	newObjs := make([]Obj, 0, len(objs)+len(objs_))
	newObjs = om.insertObjs(om.insertObjs(newObjs, objs...), objs_...)
	return newObjs
}

func (om *ObjMerge) insertObjs(objs []Obj, objs_ ...Obj) []Obj {
	for _, obj := range objs_ {
		if om.clickObj(obj) {
			objs = append(objs, obj)
		}
	}
	return objs
}

func (om *ObjMerge) clickObj(obj Obj) bool {
	name := obj.GetName()
	for _, reg := range om.regs {
		if isMatch, _ := reg.MatchString(name); isMatch {
			return false
		}
	}
	if _, seen := om.set[name]; seen {
		return false
	}
	om.set[name] = struct{}{}
	return true
}

func (om *ObjMerge) InitHideReg(hides string) {
	rs := strings.Split(hides, "\n")
	om.regs = make([]*regexp2.Regexp, 0, len(rs))
	for _, r := range rs {
		om.regs = append(om.regs, regexp2.MustCompile(r, regexp2.None))
	}
}

func (om *ObjMerge) Reset() {
	clear(om.set)
}

type ObjMask uint8

func (m ObjMask) GetObjMask() ObjMask {
	return m
}

const (
	Virtual ObjMask = 1 << iota
	NoRename
	NoRemove
	NoMove
	NoCopy
	NoWrite
	Temp
)
const (
	Locked   = NoRename | NoRemove | NoMove
	ReadOnly = Locked | NoWrite // NoRename | NoDelete | NoMove | NoWrite
)

type ObjWrapMask struct {
	Obj
	Mask ObjMask
}

func (m *ObjWrapMask) Unwrap() Obj {
	return m.Obj
}
func (m *ObjWrapMask) GetObjMask() ObjMask {
	return m.Mask
}

func GetObjMask(obj Obj) ObjMask {
	for {
		switch o := obj.(type) {
		case interface{ GetObjMask() ObjMask }:
			return o.GetObjMask()
		case ObjUnwrap:
			obj = o.Unwrap()
		default:
			return 0
		}
	}
}

func ObjHasMask(obj Obj, mask ObjMask) bool {
	return GetObjMask(obj)&mask != 0
}
