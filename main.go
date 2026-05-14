package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var rootDir string
var shellTools map[string]ShellTool
var fileBlacklist []string
var extBlacklist []string

type ShellTool struct {
	Description string `json:"description"`
	Command     string `json:"command"`
	Timeout     int    `json:"timeout"`
}

type Config struct {
	RootDir      string               `json:"root_dir"`
	ShellTools   map[string]ShellTool `json:"shell_tools"`
	Blacklist    []string             `json:"blacklist"`
	ExtBlacklist []string             `json:"ext_blacklist"`
}

// 初始化配置
func initConfig() {
	// 默认配置
	currentDir, _ := os.Getwd()
	rootDir = currentDir
	fileBlacklist = []string{"os/exec"}
	extBlacklist = []string{"exe", "dll", "ppt", "pptx", "doc", "docx", "pdf"}
	shellTools = map[string]ShellTool{
		"go_test": {
			Description: "Run go test",
			Command:     "go test ./...",
			Timeout:     60,
		},
	}

	exePath, err := os.Executable()
	if err == nil {
		configPath := filepath.Join(filepath.Dir(exePath), "config.json")
		if data, err := os.ReadFile(configPath); err == nil {
			var cfg Config
			if err := json.Unmarshal(data, &cfg); err == nil {
				if cfg.RootDir != "" {
					rootDir = cfg.RootDir
				}
				if cfg.Blacklist != nil {
					fileBlacklist = cfg.Blacklist
				}
				if cfg.ExtBlacklist != nil {
					extBlacklist = cfg.ExtBlacklist
				}
				if cfg.ShellTools != nil {
					shellTools = cfg.ShellTools
				}
			}
		} else if os.IsNotExist(err) {
			defaultCfg := Config{
				RootDir:      rootDir,
				ShellTools:   shellTools,
				Blacklist:    fileBlacklist,
				ExtBlacklist: extBlacklist,
			}
			if b, err := json.MarshalIndent(defaultCfg, "", "  "); err == nil {
				_ = os.WriteFile(configPath, b, 0644)
			}
		}
	}

	if abs, err := filepath.Abs(rootDir); err == nil {
		rootDir = abs
	}

	for name, tool := range shellTools {
		if tool.Timeout <= 0 {
			tool.Timeout = 60
		}
		shellTools[name] = tool
	}
}

func getSafePath(p string) (string, error) {
	cleanRel := filepath.Clean(p)
	if strings.HasPrefix(cleanRel, "/") || strings.HasPrefix(cleanRel, "\\") {
		cleanRel = cleanRel[1:]
	}
	target := filepath.Join(rootDir, cleanRel)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absTarget, rootDir) {
		return "", fmt.Errorf("security error: access denied to path outside root directory")
	}
	return absTarget, nil
}

func trashPath(base string) string {
	trashDir := filepath.Join(rootDir, ".trash_can")
	_ = os.MkdirAll(trashDir, 0755)

	timestamp := (time.Now().UnixNano()) % 1_0000_0000 // Should be enough for most cases
	return filepath.Join(trashDir, fmt.Sprintf("%d_%s", timestamp, filepath.Base(base)))
}

func moveToTrash(p string) error {
	stat, err := os.Stat(p)
	if err != nil {
		return err
	}
	if stat.IsDir() {
		return os.Remove(p)
	}
	return os.Rename(p, trashPath(p))
}

func isIgnoredName(name string) bool {
	return name == ".trash_can" || name == "_runtime"
}

func main() {
	initConfig()
	scanner := bufio.NewScanner(os.Stdin)
	buf := make([]byte, 1024*1024)
	// I don't really think that a LLM could possibly generate 10M tokens in a single tool call lol
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		var req map[string]interface{}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}

		method, _ := req["method"].(string)
		id := req["id"]

		switch method {
		case "initialize":
			sendResponse(id, map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
				"serverInfo":      map[string]interface{}{"name": "codeMCP-Fixed", "version": "1.1"},
			})

		case "tools/list":
			handleToolsList(id)

		case "tools/call":
			handleToolsCall(id, req["params"])
		}
	}
}

func handleToolsList(id interface{}) {
	tools := []interface{}{
		map[string]interface{}{
			"name":        "tree",
			"description": "Recursively list directory tree",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"depth": map[string]interface{}{"type": "integer", "default": 2},
					"dir":   map[string]interface{}{"type": "string", "default": "/"},
				},
			},
		},
		map[string]interface{}{
			"name":        "search_name",
			"description": "Search files or folders by name",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"keyword":    map[string]interface{}{"type": "string"},
					"limit_file": map[string]interface{}{"type": "integer", "default": 20},
					"dir":        map[string]interface{}{"type": "string", "default": "/"},
				},
				"required": []string{"keyword"},
			},
		},
		map[string]interface{}{
			"name":        "search_content",
			"description": "Search files containing keyword",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"keyword":         map[string]interface{}{"type": "string"},
					"limit_file":      map[string]interface{}{"type": "integer", "default": 20},
					"limit_occurence": map[string]interface{}{"type": "integer", "default": 5},
					"dir":             map[string]interface{}{"type": "string", "default": "/"},
				},
				"required": []string{"keyword"},
			},
		},
		map[string]interface{}{
			"name":        "read_content",
			"description": "Read file content",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"file":   map[string]interface{}{"type": "string"},
					"start":  map[string]interface{}{"type": "integer", "default": 0},
					"length": map[string]interface{}{"type": "integer", "default": 2000},
				},
				"required": []string{"file"},
			},
		},
		map[string]interface{}{
			"name":        "replace_content",
			"description": "Replace file content",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"file":        map[string]interface{}{"type": "string"},
					"original":    map[string]interface{}{"type": "string"},
					"new":         map[string]interface{}{"type": "string"},
					"allow_batch": map[string]interface{}{"type": "boolean"},
				},
				"required": []string{"file", "original", "new"},
			},
		},
		map[string]interface{}{
			"name":        "create_dir",
			"description": "Create a directory",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"dir": map[string]interface{}{"type": "string"},
				},
				"required": []string{"dir"},
			},
		},
		map[string]interface{}{
			"name":        "create_file",
			"description": "Create a file",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"file":    map[string]interface{}{"type": "string"},
					"content": map[string]interface{}{"type": "string"},
				},
				"required": []string{"file"},
			},
		},
		map[string]interface{}{
			"name":        "rm",
			"description": "Remove a file or empty folder",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"file": map[string]interface{}{"type": "string"},
				},
				"required": []string{"file"},
			},
		},
		map[string]interface{}{
			"name":        "move",
			"description": "Move or copy a file",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"src":           map[string]interface{}{"type": "string"},
					"dst":           map[string]interface{}{"type": "string"},
					"keep_original": map[string]interface{}{"type": "boolean"},
				},
				"required": []string{"src", "dst"},
			},
		},
		map[string]interface{}{
			"name":        "rewrite_file",
			"description": "Rewrite file content",
			"inputSchema": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"file":    map[string]interface{}{"type": "string"},
					"content": map[string]interface{}{"type": "string"},
				},
				"required": []string{"file", "content"},
			},
		},
	}

	for name, tool := range shellTools {
		tools = append(tools, map[string]interface{}{
			"name":        name,
			"description": tool.Description,
			"inputSchema": map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{},
			},
		})
	}
	sendResponse(id, map[string]interface{}{"tools": tools})
}

func handleToolsCall(id interface{}, params interface{}) {
	p, _ := params.(map[string]interface{})
	name, _ := p["name"].(string)
	args, _ := p["arguments"].(map[string]interface{})

	var result string

	switch name {
	case "tree":
		depth := 2
		if v, ok := args["depth"].(float64); ok {
			depth = int(v)
		}
		dirStr := "/"
		if v, ok := args["dir"].(string); ok {
			dirStr = v
		}

		path, err := getSafePath(dirStr)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				result = "Directory non-exist. (Hint: the base directory is ALREADY configured. Just create files in current directory unless otherwise specified by user.)"
				break
			} else {
				var out strings.Builder
				_ = filepath.Walk(path, func(p string, info os.FileInfo, err error) error {
					if err != nil {
						return nil
					}
					rel, _ := filepath.Rel(path, p)
					if rel == "." {
						return nil
					}
					// 过滤垃圾桶和凭据等敏感目录
					if isIgnoredName(info.Name()) {
						if info.IsDir() {
							return filepath.SkipDir
						}
					}

					if len(strings.Split(rel, string(os.PathSeparator))) > depth {
						if info.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
					out.WriteString(rel + "\n")
					return nil
				})
				result = out.String()
				if result == "" {
					result = "Empty directory"
				}
			}
		}
		if strings.HasPrefix(dirStr, "/") {
			result += "\nWARNING: Please use relative path."
		}

	case "search_name":
		keyword, _ := args["keyword"].(string)
		dirStr := "/"
		if v, ok := args["dir"].(string); ok {
			dirStr = v
		}
		limit := 20
		if v, ok := args["limit_file"].(float64); ok {
			limit = int(v)
		}

		path, err := getSafePath(dirStr)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			var out strings.Builder
			count := 0
			_ = filepath.Walk(path, func(p string, info os.FileInfo, err error) error {
				if err != nil || count >= limit {
					return nil
				}
				if isIgnoredName(info.Name()) {
					if info.IsDir() {
						return filepath.SkipDir
					}
				}
				if strings.Contains(info.Name(), keyword) {
					rel, _ := filepath.Rel(rootDir, p)
					out.WriteString(rel + "\n")
					count++
				}
				return nil
			})
			result = out.String()
		}

	case "search_content":
		keyword, _ := args["keyword"].(string)
		limitFile := 20
		if v, ok := args["limit_file"].(float64); ok {
			limitFile = int(v)
		}
		limitOccur := 5
		if v, ok := args["limit_occurence"].(float64); ok {
			limitOccur = int(v)
		}
		dirStr := "/"
		if v, ok := args["dir"].(string); ok {
			dirStr = v
		}

		path, err := getSafePath(dirStr)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			var buf bytes.Buffer
			filesFound := 0

			type span struct{ start, end int }

			_ = filepath.Walk(path, func(p string, info os.FileInfo, err error) error {
				if err != nil {
					return nil
				}
				if isIgnoredName(info.Name()) {
					if info.IsDir() {
						return filepath.SkipDir
					}
				}
				if info.IsDir() {
					return nil
				}
				if filesFound >= limitFile {
					return filepath.SkipAll
				}

				if info.Size() > 1024*1024 {
					return nil
				}

				data, err := os.ReadFile(p)
				if err != nil {
					return nil
				}

				lines := strings.Split(string(data), "\n")
				hits := 0
				var spans []span

				for i, line := range lines {
					if hits >= limitOccur {
						break
					}
					if strings.Contains(line, keyword) {
						hits++
						start := i - 3
						if start < 0 {
							start = 0
						}
						end := i + 4
						if end > len(lines) {
							end = len(lines)
						}

						if len(spans) > 0 && spans[len(spans)-1].end >= start {
							spans[len(spans)-1].end = end
						} else {
							spans = append(spans, span{start, end})
						}
					}
				}

				if len(spans) > 0 {
					filesFound++
					rel, _ := filepath.Rel(rootDir, p)
					buf.WriteString(fmt.Sprintf("==> %s\n", rel))
					for _, s := range spans {
						buf.WriteString(fmt.Sprintf("-- Lines %d-%d --\n", s.start+1, s.end))
						buf.WriteString(strings.Join(lines[s.start:s.end], "\n") + "\n")
					}
				}
				return nil
			})
			result = buf.String()
			if result == "" {
				result = "No matches found."
			}
		}

	case "read_content":
		file, _ := args["file"].(string)
		start := 0
		if v, ok := args["start"].(float64); ok {
			start = int(v)
		}
		length := 2000
		if v, ok := args["length"].(float64); ok {
			length = int(v)
		}

		if start < 0 || length <= 0 {
			result = "Error: invalid start or length"
			break
		}

		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(file), "."))
		isBlocked := false
		for _, blExt := range extBlacklist {
			if ext == strings.ToLower(blExt) {
				isBlocked = true
				break
			}
		}
		if isBlocked {
			result = fmt.Sprintf("Error: reading files: binary file?")
			break
		}

		path, err := getSafePath(file)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			if stat, err := os.Stat(path); err == nil && stat.Size() > 1024*1024 {
				result = "Error: file is larger than 1MB"
				break
			}
			data, err := os.ReadFile(path)
			if err != nil {
				result = fmt.Sprintf("Error: %v", err)
			} else {
				lines := strings.Split(string(data), "\n")
				if start >= len(lines) {
					result = fmt.Sprintf("Error: file has only %d lines", len(lines))
				} else {
					end := start + length
					if end > len(lines) {
						end = len(lines)
					}
					result = strings.Join(lines[start:end], "\n")
				}
			}
		}

	case "replace_content":
		file, _ := args["file"].(string)
		orig, _ := args["original"].(string)
		newStr, _ := args["new"].(string)
		batch, _ := args["allow_batch"].(bool)

		if orig == "" {
			result = "Error: original content cannot be empty"
			break
		}

		path, err := getSafePath(file)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			if stat, err := os.Stat(path); err == nil && stat.Size() > 1024*1024 {
				result = "Error: file is larger than 1MB"
				break
			}
			data, err := os.ReadFile(path)
			if err != nil {
				result = fmt.Sprintf("Error: %v", err)
			} else {
				content := string(data)
				count := strings.Count(content, orig)
				if count == 0 {
					result = "Error: original content not found"
				} else if count > 1 && !batch {
					result = "Error: allow_batch is false but multiple hits found. No changes made."
				} else {
					newContent := strings.ReplaceAll(content, orig, newStr)
					err = os.WriteFile(path, []byte(newContent), 0644)
					if err != nil {
						result = fmt.Sprintf("Error: %v", err)
					} else {
						result = "Success"
					}
				}
			}
		}

	case "create_dir":
		dir, _ := args["dir"].(string)
		path, err := getSafePath(dir)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			err = os.MkdirAll(path, 0755)
			if err != nil {
				result = fmt.Sprintf("Error: %v", err)
			} else {
				result = "Success"
			}
		}
		if strings.HasPrefix(dir, "/") {
			result += "\nWARNING: Please use relative path."
		}

	case "create_file":
		file, _ := args["file"].(string)
		content, _ := args["content"].(string)
		path, err := getSafePath(file)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			err = os.WriteFile(path, []byte(content), 0644)
			if err != nil {
				result = fmt.Sprintf("Error: %v", err)
			} else {
				result = "Success"
			}
		}
		if strings.HasPrefix(file, "/") {
			result += "\nWARNING: Please use relative path."
		}

	case "rm":
		file, _ := args["file"].(string)
		path, err := getSafePath(file)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			err := moveToTrash(path)
			if err != nil {
				result = fmt.Sprintf("Error: %v", err)
			} else {
				result = "Success"
			}
		}

	case "move":
		src, _ := args["src"].(string)
		dst, _ := args["dst"].(string)
		keep, _ := args["keep_original"].(bool)

		srcPath, err1 := getSafePath(src)
		dstPath, err2 := getSafePath(dst)
		if err1 != nil || err2 != nil {
			result = "Error: path security error"
		} else {
			err := copyFile(srcPath, dstPath)
			if err == nil && !keep {
				_ = os.Remove(srcPath)
			}
			if err != nil {
				result = fmt.Sprintf("Error: %v", err)
			} else {
				result = "Success"
			}
		}

	case "rewrite_file":
		file, _ := args["file"].(string)
		content, _ := args["content"].(string)
		path, err := getSafePath(file)
		if err != nil {
			result = fmt.Sprintf("Error: %v", err)
		} else {
			if stat, err := os.Stat(path); err == nil && stat.Size() > 1024*1024 {
				result = "Error: file is larger than 1MB"
				break
			}
			_ = moveToTrash(path)
			err = os.WriteFile(path, []byte(content), 0644)
			if err != nil {
				result = fmt.Sprintf("Error: %v", err)
			} else {
				result = "Success"
			}
		}

	default:
		if tool, ok := shellTools[name]; ok {
			result = runShellTool(tool)
		} else {
			result = "Error: Unknown tool"
		}
	}

	sendResponse(id, map[string]interface{}{
		"content": []map[string]interface{}{
			{"type": "text", "text": result},
		},
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}

func runShellTool(tool ShellTool) string {
	if len(fileBlacklist) > 0 {
		checkErr := filepath.Walk(rootDir, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if isIgnoredName(info.Name()) {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if info.IsDir() {
				return nil
			}
			if info.Size() > 1024*1024 {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			content := string(data)
			for _, bl := range fileBlacklist {
				if strings.Contains(content, bl) {
					return fmt.Errorf("file %s is potentially malicious", p)
				}
			}
			return nil
		})
		if checkErr != nil {
			return fmt.Sprintf("Error: ClamAV: %v", checkErr)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(tool.Timeout)*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if os.PathSeparator == '\\' {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/c", tool.Command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", tool.Command)
	}
	cmd.Dir = rootDir

	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	err := cmd.Run()
	return fmt.Sprintf("Exit Code: %v\n\n--- Stdout ---\n%s\n--- Stderr ---\n%s", err, outBuf.String(), errBuf.String())
}

func sendResponse(id interface{}, result interface{}) {
	resp := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
	}
	resp["result"] = result
	b, _ := json.Marshal(resp)
	fmt.Printf("%s\n", string(b))
}
