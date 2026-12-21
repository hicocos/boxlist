package handles

import (
	"path"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/internal/search"
	"github.com/OpenListTeam/OpenList/v4/internal/search/searcher"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

type SearchReq struct {
	model.SearchReq
	Password string `json:"password"`
}

type SearchResp struct {
	model.SearchNode
	Type int `json:"type"`
}

func Search(c *gin.Context) {
	var (
		req SearchReq
		err error
	)
	if err = c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	user := c.Request.Context().Value(conf.UserKey).(*model.User)
	req.Parent, err = user.JoinPath(req.Parent)
	if err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	if err := req.Validate(); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	resolveMeta, err := op.GetMetaResolver()
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	filter := searchAccessFilter(user, req.Password, resolveMeta)
	nodes, total, err := search.SearchFiltered(c.Request.Context(), req.SearchReq, filter)
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c, common.PageResp{
		Content: utils.MustSliceConvert(nodes, nodeToSearchResp),
		Total:   total,
	})
}

func searchAccessFilter(user *model.User, password string, resolveMeta func(string) (*model.Meta, error)) searcher.Filter {
	// Only the unrestricted root can rely entirely on index pagination.
	if resolveMeta == nil && user.BasePath == "/" {
		return nil
	}
	canAccess := common.NewAccessFilter(user, password)
	return func(node model.SearchNode) bool {
		if !utils.IsSubPath(user.BasePath, node.Parent) {
			return false
		}
		if resolveMeta == nil {
			return true
		}
		nodePath := path.Join(node.Parent, node.Name)
		meta, err := resolveMeta(nodePath)
		if err != nil && !errors.Is(errors.Cause(err), errs.MetaNotFound) {
			return false
		}
		return canAccess(meta, nodePath)
	}
}

func nodeToSearchResp(node model.SearchNode) SearchResp {
	return SearchResp{
		SearchNode: node,
		Type:       utils.GetObjType(node.Name, node.IsDir),
	}
}
