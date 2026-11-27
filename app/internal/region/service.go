// service.go 行政区域域 —— 省 / 市 / 区县三级联动。
package region

import "context"

// Region 行政区划行。
type Region struct {
	Code       string `json:"code" gorm:"column:region_code;primaryKey"`
	Name       string `json:"name" gorm:"column:name"`
	ParentCode string `json:"parent_code,omitempty" gorm:"column:parent_code"`
	Level      int    `json:"level" gorm:"column:level"`
	Sort       int    `json:"-" gorm:"column:sort"`
}

func (Region) TableName() string { return "wys_regions" }

// Option 级联选择项。
type Option struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Node 树节点。
type Node struct {
	Code     string `json:"code"`
	Name     string `json:"name"`
	Children []Node `json:"children,omitempty"`
}

// Repository 行政区划仓储。
type Repository interface {
	ListByParent(ctx context.Context, parentCode string) ([]Region, error)
	ListAll(ctx context.Context) ([]Region, error)
}

// Service 行政区划域。
type Service struct {
	repo Repository
}

func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

// List GET /api/v1/regions?parent_code=：parent_code 为空返回省级。
func (s *Service) List(ctx context.Context, parentCode string) ([]Option, error) {
	rows, err := s.repo.ListByParent(ctx, parentCode)
	if err != nil {
		return nil, err
	}
	out := make([]Option, 0, len(rows))
	for _, row := range rows {
		out = append(out, Option{Code: row.Code, Name: row.Name})
	}
	return out, nil
}

// Tree GET /api/v1/regions/tree：省 → 市 → 区县。
func (s *Service) Tree(ctx context.Context) ([]Node, error) {
	rows, err := s.repo.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	children := map[string][]Node{}
	for _, row := range rows {
		if row.Level == 1 {
			continue
		}
		children[row.ParentCode] = append(children[row.ParentCode], Node{Code: row.Code, Name: row.Name})
	}
	// 第二遍挂区县，保证顺序与 sort 一致。
	for parent, cities := range children {
		for i := range cities {
			cities[i].Children = children[cities[i].Code]
		}
		children[parent] = cities
	}
	provinces := make([]Node, 0, 34)
	for _, row := range rows {
		if row.Level != 1 {
			continue
		}
		provinces = append(provinces, Node{Code: row.Code, Name: row.Name, Children: children[row.Code]})
	}
	return provinces, nil
}
