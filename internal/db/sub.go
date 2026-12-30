package db

import (
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func ListSubRules() ([]model.SubRule, error) {
	var rules []model.SubRule
	err := db.Order("id asc").Find(&rules).Error
	return rules, err
}

func ListEnabledSubRules() ([]model.SubRule, error) {
	var rules []model.SubRule
	err := db.Where("enabled = ?", true).Order("id asc").Find(&rules).Error
	return rules, err
}

func GetSubRuleByID(id uint) (*model.SubRule, error) {
	var rule model.SubRule
	err := db.First(&rule, id).Error
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func GetSubRuleBySlug(slug string) (*model.SubRule, error) {
	var rule model.SubRule
	err := db.Where("slug = ?", slug).First(&rule).Error
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func CreateSubRule(rule *model.SubRule) error {
	return db.Create(rule).Error
}

func UpdateSubRule(rule *model.SubRule) error {
	return db.Save(rule).Error
}

func DeleteSubRule(id uint) error {
	return db.Delete(&model.SubRule{}, id).Error
}
