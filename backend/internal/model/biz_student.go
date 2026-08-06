package model

import (
	"time"

	"gorm.io/gorm"
)

// BizStudent 学生信息（示例业务 CRUD）
type BizStudent struct {
	ID        int64          `gorm:"primarykey" json:"id"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
	Name      string         `gorm:"size:50;not null" json:"name"`
	StudentNo string         `gorm:"size:32;uniqueIndex" json:"student_no"`
	Gender    string         `gorm:"size:10" json:"gender"`
	Age       *int           `json:"age"`
	Phone     string         `gorm:"size:20" json:"phone"`
	Email     string         `gorm:"size:100" json:"email"`
	Address   string         `gorm:"size:255" json:"address"`
}

func (BizStudent) TableName() string { return "biz_student" }
