package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"godb/gojs"
)

// decodeJSON 把响应体解成 map，失败就直接判死（测试里没必要容错）。
func decodeJSON(t *testing.T, body string) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("响应不是 JSON：%s", body)
	}
	return out
}

// ---- 上传：Request.File / Files（手册 §4.1.1）----

// multipartBody 拼一个 multipart 请求体：一个文本字段 + 一个文件。
func multipartBody(field, filename, ctype, content, textName, textValue string) string {
	parts := []string{}
	if textName != "" {
		parts = append(parts,
			"--BOUNDARY",
			`Content-Disposition: form-data; name="`+textName+`"`,
			"",
			textValue,
		)
	}
	parts = append(parts,
		"--BOUNDARY",
		`Content-Disposition: form-data; name="`+field+`"; filename="`+filename+`"`,
		"Content-Type: "+ctype,
		"",
		content,
		"--BOUNDARY--",
		"",
	)
	return strings.Join(parts, "\r\n")
}

// multipartFiles 拼一个 multipart 请求体：同一个字段名可带多个文件。
func multipartFiles(field string, files [][2]string) string {
	parts := []string{}
	for _, f := range files {
		parts = append(parts,
			"--BOUNDARY",
			`Content-Disposition: form-data; name="`+field+`"; filename="`+f[0]+`"`,
			"Content-Type: application/octet-stream",
			"",
			f[1],
		)
	}
	parts = append(parts, "--BOUNDARY--", "")
	return strings.Join(parts, "\r\n")
}

func uploadServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	s, root := jsAppServer(t)
	writeScript(t, root, "up.js", `
const f = Request.File("doc");
if (f === null) {
    Response.Fail(400, "没有收到文件");
    return;
}
const priv = f.save("files/uploads/" + f.filename);
const pub = f.save("wwwroot/uploads/" + f.filename);
Response.Ok({
    field: f.field,
    filename: f.filename,
    size: f.size,
    type: f.type,
    privatePath: priv,
    publicPath: pub,
    form: Request.Form.title,
    count: Object.keys(Request.Files).length
});
`)
	return s, root, s.dataRoot()
}

func TestUploadSave(t *testing.T) {
	s, _, dataDir := uploadServer(t)

	body := multipartBody("doc", "a.txt", "text/plain", "hello 上传", "title", "标题")
	rr := runApp(t, s, "POST", "/app/up", body,
		map[string]string{"Content-Type": "multipart/form-data; boundary=BOUNDARY"})
	if rr.Code != 200 {
		t.Fatalf("上传失败 %d %q", rr.Code, rr.Body.String())
	}
	got := decodeJSON(t, rr.Body.String())

	if got["filename"] != "a.txt" || got["type"] != "text/plain" {
		t.Errorf("文件元信息不对：%v", got)
	}
	if got["size"].(float64) != float64(len("hello 上传")) {
		t.Errorf("size = %v", got["size"])
	}
	// 文本字段仍然进 Form
	if got["form"] != "标题" {
		t.Errorf("Form.title = %v", got["form"])
	}
	if got["count"].(float64) != 1 {
		t.Errorf("Files 里应当 1 个文件，得到 %v", got["count"])
	}

	// 私有落点：返回相对路径，文件确实在数据目录下
	priv, _ := got["privatePath"].(string)
	if priv != "files/uploads/a.txt" {
		t.Errorf("私有路径 = %q", priv)
	}
	b, err := os.ReadFile(filepath.Join(gojs.SiteRoot(dataDir, "default"), filepath.FromSlash(priv)))
	if err != nil || string(b) != "hello 上传" {
		t.Errorf("私有文件内容不对：%q %v", string(b), err)
	}

	// 公开落点：返回 URL，文件在 wwwroot 下
	pub, _ := got["publicPath"].(string)
	if pub != "/wwwroot/uploads/a.txt" {
		t.Errorf("公开路径 = %q", pub)
	}
	if _, err := os.Stat(filepath.Join(gojs.SiteRoot(dataDir, "default"), "wwwroot", "uploads", "a.txt")); err != nil {
		t.Errorf("公开文件没写出来：%v", err)
	}
}

// 同名字段多文件：File/Files 仍返回第一个（老语义），FilesOf 返回全部。
func TestUploadSameFieldMultiple(t *testing.T) {
	s, root := jsAppServer(t)
	dataDir := s.dataRoot()
	writeScript(t, root, "multi.js", `
const first = Request.File("photos");
const all = Request.FilesOf("photos");
const saved = all.map((f) => f.save("files/" + f.filename));
Response.Ok({
    firstName: first.filename,
    count: all.length,
    names: all.map((f) => f.field),
    filenames: all.map((f) => f.filename),
    sizes: all.map((f) => f.size),
    saved: saved,
    filesKeyCount: Object.keys(Request.Files).length,
    missing: Request.FilesOf("nope").length
});
`)
	body := multipartFiles("photos", [][2]string{{"a.png", "AAA"}, {"b.png", "BBBB"}})
	rr := runApp(t, s, "POST", "/app/multi", body,
		map[string]string{"Content-Type": "multipart/form-data; boundary=BOUNDARY"})
	if rr.Code != 200 {
		t.Fatalf("多文件上传失败 %d %q", rr.Code, rr.Body.String())
	}
	got := decodeJSON(t, rr.Body.String())

	if got["firstName"] != "a.png" {
		t.Errorf("File() 应仍取第一个 a.png，得到 %v", got["firstName"])
	}
	if got["count"].(float64) != 2 {
		t.Errorf("FilesOf 应有 2 个文件，得到 %v", got["count"])
	}
	if got["filesKeyCount"].(float64) != 1 {
		t.Errorf("Files 仍应只有 1 个字段键，得到 %v", got["filesKeyCount"])
	}
	if got["missing"].(float64) != 0 {
		t.Errorf("不存在的字段应返回空数组，得到 %v", got["missing"])
	}
	names, _ := got["filenames"].([]interface{})
	if len(names) != 2 || names[0] != "a.png" || names[1] != "b.png" {
		t.Errorf("文件名/顺序不对：%v", names)
	}
	// 每个文件都真的写出来了，且各自内容正确
	for name, want := range map[string]string{"a.png": "AAA", "b.png": "BBBB"} {
		b, err := os.ReadFile(filepath.Join(gojs.SiteRoot(dataDir, "default"), "files", name))
		if err != nil || string(b) != want {
			t.Errorf("文件 %s 内容不对：%q %v", name, string(b), err)
		}
	}
}

// 没有文件时：Files 是空对象、File 返回 null（脚本可以无条件取）。
func TestUploadAbsent(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "nofile.js", `
Response.Ok({
    isNull: Request.File("doc") === null,
    keys: Object.keys(Request.Files).length
});
`)
	rr := runApp(t, s, "GET", "/app/nofile", "", nil)
	got := decodeJSON(t, rr.Body.String())
	if got["isNull"] != true || got["keys"].(float64) != 0 {
		t.Errorf("没有文件时的行为不对：%v", got)
	}
}

// 路径越界与数据库地盘都要挡住。
func TestUploadSaveGuards(t *testing.T) {
	s, root := jsAppServer(t)
	cases := []struct{ name, path, want string }{
		{"上级目录", `"../escape.txt"`, "跑出数据目录"},
		{"绝对路径", `"/etc/passwd"`, "不能是绝对路径"},
		{"写数据库", `"db/x.bin"`, "数据库自己的地盘"},
		{"写配置", `"config.json"`, "数据库自己的地盘"},
	}
	for _, c := range cases {
		writeScript(t, root, "guard.js", `
const f = Request.File("doc");
f.save(`+c.path+`);
`)
		body := multipartBody("doc", "a.txt", "text/plain", "x", "", "")
		rr := runApp(t, s, "POST", "/app/guard", body,
			map[string]string{"Content-Type": "multipart/form-data; boundary=BOUNDARY"})
		if rr.Code == 200 {
			t.Errorf("%s：应当拒绝，实际成功", c.name)
			continue
		}
		if !strings.Contains(rr.Body.String(), c.want) {
			t.Errorf("%s：报错里没有 %q：%s", c.name, c.want, rr.Body.String())
		}
	}
}
