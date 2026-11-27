package handles

import (
	"errors"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/search"
	"github.com/OpenListTeam/OpenList/v4/internal/setting"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

type UpdateIndexReq struct {
	Paths    []string `json:"paths"`
	MaxDepth int      `json:"max_depth"`
}

func BuildIndex(c *gin.Context) {
	err := search.StartIndex([]string{"/"}, setting.GetInt(conf.MaxIndexDepth, 20), true)
	if err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	common.SuccessResp(c)
}

func UpdateIndex(c *gin.Context) {
	var req UpdateIndexReq
	if err := c.ShouldBind(&req); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	if err := search.StartIndex(req.Paths, req.MaxDepth, false); err != nil {
		common.ErrorResp(c, err, 400)
		return
	}
	common.SuccessResp(c)
}

func StopIndex(c *gin.Context) {
	if !search.StopIndex() {
		common.ErrorStrResp(c, "index is not running", 400)
		return
	}
	common.SuccessResp(c)
}

func ClearIndex(c *gin.Context) {
	if err := search.Clear(c); err != nil {
		code := 500
		if errors.Is(err, errs.BuildIndexIsRunning) {
			code = 400
		}
		common.ErrorResp(c, err, code)
		return
	}
	common.SuccessResp(c)
}

func GetProgress(c *gin.Context) {
	progress, err := search.Progress()
	if err != nil {
		common.ErrorResp(c, err, 500)
		return
	}
	common.SuccessResp(c, progress)
}
