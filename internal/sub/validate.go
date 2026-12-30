package sub

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// ValidateYAMLContent checks that data is non-empty, free of accidental markdown
// code fences, and parses cleanly as YAML.
func ValidateYAMLContent(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("YAML 内容为空")
	}
	// Strip UTF-8 BOM if present
	trimmed = bytes.TrimPrefix(trimmed, []byte("\xef\xbb\xbf"))
	if bytes.HasPrefix(trimmed, []byte("```")) {
		return errors.New("检测到 Markdown 代码块标记 (```)，请先去掉 AI 回复首尾的代码块标记后再上传")
	}
	var node yaml.Node
	if err := yaml.Unmarshal(trimmed, &node); err != nil {
		return fmt.Errorf("YAML 格式错误: %w", err)
	}
	if node.Kind == 0 || len(node.Content) == 0 {
		return errors.New("YAML 内容不包含有效文档")
	}
	// Quick sanity check: trailing fence left by AI
	lines := strings.Split(string(trimmed), "\n")
	if len(lines) > 0 && strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "```") {
		return errors.New("文件末尾检测到多余的 Markdown 代码块标记 (```)，请移除后再上传")
	}
	return nil
}
