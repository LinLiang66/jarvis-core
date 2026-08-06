package store

import (
	"context"

	"gorm.io/gorm"

	"jarvis-core/backend/internal/infra/base"
	"jarvis-core/backend/internal/model"
)

type BizStudentRepository struct{ base.CRUD }

func NewBizStudentRepository(db *gorm.DB) *BizStudentRepository {
	return &BizStudentRepository{CRUD: base.CRUD{DB: db}}
}

func (r *BizStudentRepository) AutoMigrate(ctx context.Context) error {
	return r.DB.WithContext(ctx).AutoMigrate(&model.BizStudent{})
}

type BizStudentFilter struct {
	Name      string
	StudentNo string
	Gender    string
	Age       string
}

func (r *BizStudentRepository) List(ctx context.Context, pq PageQuery, f BizStudentFilter) ([]model.BizStudent, int64, error) {
	return ListPage[model.BizStudent](ctx, r.DB, pq, func(q *gorm.DB) *gorm.DB {
		if f.Name != "" {
			q = q.Where("name LIKE ?", "%"+f.Name+"%")
		}
		if f.StudentNo != "" {
			q = q.Where("student_no LIKE ?", "%"+f.StudentNo+"%")
		}
		if f.Gender != "" {
			q = q.Where("gender = ?", f.Gender)
		}
		if f.Age != "" {
			q = q.Where("age = ?", f.Age)
		}
		return q
	})
}

func (r *BizStudentRepository) GetByID(ctx context.Context, id any) (*model.BizStudent, error) {
	var row model.BizStudent
	if err := r.DB.WithContext(ctx).First(&row, id).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *BizStudentRepository) Create(ctx context.Context, row *model.BizStudent) error {
	return r.DB.WithContext(ctx).Create(row).Error
}

func (r *BizStudentRepository) Save(ctx context.Context, row *model.BizStudent) error {
	return r.DB.WithContext(ctx).Save(row).Error
}

func (r *BizStudentRepository) DeleteByIDs(ctx context.Context, ids []string) error {
	return r.DB.WithContext(ctx).Delete(&model.BizStudent{}, ids).Error
}
