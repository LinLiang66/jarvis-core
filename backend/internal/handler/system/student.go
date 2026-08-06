package system

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"jarvis-core/backend/internal/database"
	"jarvis-core/backend/internal/model"
	"jarvis-core/backend/internal/pkg/parseid"
	"jarvis-core/backend/internal/pkg/response"
	"jarvis-core/backend/internal/pkg/serialize"
	"jarvis-core/backend/internal/store"
)

type StudentHandler struct{ app *database.App }

func NewStudentHandler(app *database.App) *StudentHandler { return &StudentHandler{app: app} }

func (h *StudentHandler) Register(rg *gin.RouterGroup) {
	g := rg.Group("/student")
	g.GET("/list", h.List)
	g.GET("/:id", h.Detail)
	g.POST("", h.Create)
	g.PUT("/:id", h.Update)
	g.POST("/delete", h.Delete)
}

func studentDTO(row model.BizStudent) map[string]any {
	var age any
	if row.Age != nil {
		age = *row.Age
	}
	return map[string]any{
		"id":         serialize.IDStr(row.ID),
		"name":       row.Name,
		"studentNo":  row.StudentNo,
		"gender":     row.Gender,
		"age":        age,
		"phone":      row.Phone,
		"email":      row.Email,
		"address":    row.Address,
		"created_at": serialize.FormatTime(row.CreatedAt),
		"updated_at": serialize.FormatTime(row.UpdatedAt),
	}
}

func (h *StudentHandler) List(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "10"))
	list, total, err := h.app.Stores.BizStudent.List(c.Request.Context(), store.PageQuery{Page: page, Size: size}, store.BizStudentFilter{
		Name:      c.Query("name"),
		StudentNo: c.Query("studentNo"),
		Gender:    c.Query("gender"),
		Age:       c.Query("age"),
	})
	if err != nil {
		response.Fail(c, 500, err.Error())
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, row := range list {
		out = append(out, studentDTO(row))
	}
	response.Page(c, out, int(total), page, size)
}

func (h *StudentHandler) Detail(c *gin.Context) {
	id, err := parseid.GinKey(c, "id")
	if err != nil {
		response.Fail(c, 400, err.Error())
		return
	}
	row, err := h.app.Stores.BizStudent.GetByID(c.Request.Context(), id)
	if err != nil {
		response.Fail(c, 404, "记录不存在")
		return
	}
	response.OK(c, studentDTO(*row))
}

func bindStudentFields(raw map[string]any, row *model.BizStudent) {
	if v, ok := raw["name"].(string); ok {
		row.Name = v
	}
	if v, ok := raw["studentNo"].(string); ok {
		row.StudentNo = v
	}
	if v, ok := raw["gender"].(string); ok {
		row.Gender = v
	}
	if v, ok := raw["phone"].(string); ok {
		row.Phone = v
	}
	if v, ok := raw["email"].(string); ok {
		row.Email = v
	}
	if v, ok := raw["address"].(string); ok {
		row.Address = v
	}
	if v, ok := raw["age"].(float64); ok {
		age := int(v)
		row.Age = &age
	} else if raw["age"] == nil {
		row.Age = nil
	}
}

func (h *StudentHandler) Create(c *gin.Context) {
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		response.Fail(c, 400, "参数错误")
		return
	}
	row := model.BizStudent{}
	bindStudentFields(raw, &row)
	if row.Name == "" {
		response.Fail(c, 400, "姓名不能为空")
		return
	}
	if err := h.app.Stores.BizStudent.Create(c.Request.Context(), &row); err != nil {
		response.Fail(c, 500, err.Error())
		return
	}
	response.OK(c, studentDTO(row))
}

func (h *StudentHandler) Update(c *gin.Context) {
	id, err := parseid.GinKey(c, "id")
	if err != nil {
		response.Fail(c, 400, err.Error())
		return
	}
	row, err := h.app.Stores.BizStudent.GetByID(c.Request.Context(), id)
	if err != nil {
		response.Fail(c, 404, "记录不存在")
		return
	}
	var raw map[string]any
	if err := c.ShouldBindJSON(&raw); err != nil {
		response.Fail(c, 400, "参数错误")
		return
	}
	bindStudentFields(raw, row)
	if row.Name == "" {
		response.Fail(c, 400, "姓名不能为空")
		return
	}
	if err := h.app.Stores.BizStudent.Save(c.Request.Context(), row); err != nil {
		response.Fail(c, 500, err.Error())
		return
	}
	response.OK(c, studentDTO(*row))
}

func (h *StudentHandler) Delete(c *gin.Context) {
	ids, err := parseid.BindDeleteIDs(c)
	if err != nil {
		response.Fail(c, 400, err.Error())
		return
	}
	if err := h.app.Stores.BizStudent.DeleteByIDs(c.Request.Context(), ids); err != nil {
		response.Fail(c, 500, err.Error())
		return
	}
	response.OK(c, nil)
}
