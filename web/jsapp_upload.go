package web

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"godb/gojs"
)

// ---- 上传（手册 §4.1.1）----
//
// 为什么默认不写进 wwwroot：传上来的东西**不一定是要公开的**。放进去就等于
// 立刻拿到一个公开 URL —— 传一个 .html 上去，就是给自己开了个存储型 XSS 的口子。
//
// 所以：文件先留在内存里，**存哪儿由脚本说了算**：
//
//	f.save("files/receipts/a.pdf")        → <数据目录>/files/receipts/a.pdf（私有）
//	f.save("wwwroot/uploads/a.png")       → 公开，返回 "/wwwroot/uploads/a.png"
//
// 两条硬边界：不能跑出数据目录（`..` / 绝对路径），不能写数据库自己的地盘
// （`db/`、`config.json`）。

const (
	// maxFileBytes 是单个文件的上限。整包上限见 maxUploadBodyBytes。
	maxFileBytes = 16 << 20
	// maxUploadBodyBytes 是 multipart 请求体的上限（含文本字段）。
	// 比普通 JSON 的 4MB 宽，因为上传本来就是"大一点的东西"。
	maxUploadBodyBytes = 16 << 20
)

// jsUpload 是一个上传的文件（在内存里，请求结束就没了）。
type jsUpload struct {
	field    string // 表单字段名
	filename string // 客户端给的文件名（不可信，只用来展示/拼默认名）
	ctype    string // multipart 里声明的类型（客户端说了算）
	data     []byte
}

// bodyLimit 按 Content-Type 决定请求体上限：multipart 放宽到 16MB。
func bodyLimit(r *http.Request) int64 {
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		return maxUploadBodyBytes
	}
	return maxBodyBytes
}

// parseUploads 取出 multipart 里的**文件**部分（文本字段由 formFields 负责）。
//
// 返回「字段名 → 该文件名的全部文件」（同名字段一份不丢，顺序即上传顺序）。
// Request.File(name) / Request.Files[name] 仍取第一个（老脚本零改动），
// 要全部就用 Request.FilesOf(name)。
//
// 第二个返回值表示"有文件超过单个上限"：这种情况必须让请求失败，
// 而不是悄悄少一个文件 —— 用户会以为传上去了。
func parseUploads(r *http.Request, body []byte) (map[string][]*jsUpload, bool) {
	mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		return nil, false
	}
	boundary := params["boundary"]
	if boundary == "" {
		return nil, false
	}
	out := map[string][]*jsUpload{}
	tooBig := false
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		if p.FileName() == "" {
			_ = p.Close()
			continue // 文本字段，交给 Form
		}
		b, rerr := io.ReadAll(io.LimitReader(p, maxFileBytes+1))
		_ = p.Close()
		if rerr != nil {
			break
		}
		if len(b) > maxFileBytes {
			tooBig = true
			continue
		}
		name := p.FormName()
		out[name] = append(out[name], &jsUpload{
			field:    name,
			filename: p.FileName(),
			ctype:    p.Header.Get("Content-Type"),
			data:     b,
		})
	}
	return out, tooBig
}

// firstUpload 取一个字段的第一个文件；没有就是 nil。
// Request.File / Request.Files 走它，保持"一个字段一个文件"的老语义。
func firstUpload(files map[string][]*jsUpload, name string) *jsUpload {
	list := files[name]
	if len(list) == 0 {
		return nil
	}
	return list[0]
}

// buildFilesObject 生成 Request.Files（字段名 → 第一个文件对象）。
//
// 同名字段有多个时也只给第一个 —— 这是老 API 的语义，不能因为新增
// FilesOf 就悄悄改变；需要全部的脚本显式调 Request.FilesOf(name)。
func buildFilesObject(files map[string][]*jsUpload, dataDir string) *gojs.Object {
	obj := gojs.NewObject()
	for name, list := range files {
		if len(list) == 0 {
			continue
		}
		obj.Set(name, uploadObject(list[0], dataDir))
	}
	return obj
}

// buildFilesOfObject 生成某个字段的全部文件数组（Request.FilesOf 的返回值）。
func buildFilesOfObject(files map[string][]*jsUpload, name, dataDir string) *gojs.Array {
	list := files[name]
	items := make([]gojs.Value, 0, len(list))
	for _, f := range list {
		items = append(items, uploadObject(f, dataDir))
	}
	return &gojs.Array{Items: items}
}

// uploadObject 把单个文件包成脚本能用的对象。
func uploadObject(u *jsUpload, dataDir string) *gojs.Object {
	obj := gojs.NewObject()
	obj.Set("field", gojs.String(u.field))
	obj.Set("filename", gojs.String(u.filename))
	obj.Set("size", gojs.Number(len(u.data)))
	obj.Set("type", gojs.String(u.ctype))
	obj.Set("save", gojs.NewNative("save", func(args []gojs.Value) (gojs.Value, error) {
		url, err := saveUpload(dataDir, u, argText(args, 0))
		if err != nil {
			return gojs.Null, err
		}
		return gojs.String(url), nil
	}))
	return obj
}

// saveUpload 把文件写到**数据目录**下的相对路径，返回可用的路径。
//
// 落点在 wwwroot 下时返回 URL（`/wwwroot/…`），否则返回相对路径（私有的，
// 脚本可以把它存进库、下次再用别的接口读出来）。
func saveUpload(dataDir string, u *jsUpload, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", fmt.Errorf("save 要一个相对路径，比如 save(\"files/a.pdf\") 或 save(\"wwwroot/uploads/a.png\")")
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") {
		return "", fmt.Errorf("save 的路径要相对于数据目录，不能是绝对路径：%q", rel)
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("save 的路径跑出数据目录了：%q", rel)
	}
	lower := strings.ToLower(clean)
	if lower == "config.json" || lower == "db" || strings.HasPrefix(lower, "db/") {
		return "", fmt.Errorf("save 不能写进 %q：那是数据库自己的地盘", clean)
	}
	if dataDir == "" {
		return "", fmt.Errorf("不知道数据目录，无法保存文件")
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(root, filepath.FromSlash(clean))
	if dir := filepath.Dir(dst); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("建目录失败：%w", err)
		}
	}
	if err := os.WriteFile(dst, u.data, 0o644); err != nil {
		return "", fmt.Errorf("写文件失败：%w", err)
	}
	if strings.HasPrefix(lower, "wwwroot/") {
		return "/" + clean, nil // /wwwroot/uploads/a.png
	}
	return clean, nil
}
