package web

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// EnsureSiteLayout 把老布局迁进站点目录（一次性、幂等）。
//
// 老布局：
//
//	<data>/web/*.js  api/  lib/  jsconfig.json  gojs.d.ts
//	<data>/wwwroot/
//
// 新布局：
//
//	<data>/web/default/…（脚本与 jsconfig/d.ts）
//	<data>/web/default/wwwroot/…（静态资源，跟着站点走）
//
// 为什么要复制而不是直接 rename：rename 跨设备会失败，而且中途失败会留下
// "一半在这里、一半在那里"的状态 —— 那种状态比不迁更难查。所以每一条都是
// 复制 → 校验（文件数与字节数）→ 才删原件；任何一步失败就停在那里并保留原件。
func EnsureSiteLayout(dataRoot, mainSite string) ([]string, error) {
	if dataRoot == "" {
		return nil, nil
	}
	if mainSite == "" {
		mainSite = "default"
	}
	webDir := filepath.Join(dataRoot, "web")
	defDir := filepath.Join(webDir, mainSite)
	staticOld := filepath.Join(dataRoot, "wwwroot")

	if fi, err := os.Stat(defDir); err == nil && fi.IsDir() {
		return nil, nil // 已经是站点布局
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	// 老 web/ 里有什么可搬的？（新装环境是空目录或根本不存在）
	entries, err := os.ReadDir(webDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	hasStatic := false
	if fi, err := os.Stat(staticOld); err == nil && fi.IsDir() {
		hasStatic = true
	}
	if len(entries) == 0 && !hasStatic {
		return nil, nil // 全新安装：交给 EnsureSiteWorkspace 建
	}
	// v5 防重复迁移：web/ 下只要有一个子目录已带 db.js（站点标志），就说明
	// 这里已经是「web/<站点>/」的新布局，老迁移不能把别的站点目录整个搬进
	// defDir。踩过的坑：v5 把 mainSite 换成 console 后，web/console/ 还没建，
	// 老迁移把 web/default/ 当普通条目搬成了 web/console/default/，污染了
	// 控制台目录，编辑器文件树里凭空多出一层 default/。
	for _, e := range entries {
		if !e.IsDir() || e.Name() == mainSite {
			continue
		}
		if _, err := os.Stat(filepath.Join(webDir, e.Name(), "db.js")); err == nil {
			return nil, nil // 已是站点布局，什么都不搬
		}
	}

	if err := os.MkdirAll(defDir, 0o755); err != nil {
		return nil, err
	}
	var moved []string
	for _, e := range entries {
		src := filepath.Join(webDir, e.Name())
		dst := filepath.Join(defDir, e.Name())
		if err := copyThenRemove(src, dst); err != nil {
			return moved, fmt.Errorf("迁移 %s 失败：%w", src, err)
		}
		moved = append(moved, e.Name())
	}
	if hasStatic {
		if err := copyThenRemove(staticOld, filepath.Join(defDir, "wwwroot")); err != nil {
			return moved, fmt.Errorf("迁移 %s 失败：%w", staticOld, err)
		}
		moved = append(moved, "wwwroot")
	}
	return moved, nil
}

// copyThenRemove 复制（文件或整棵目录）→ 校验 → 删原件。
func copyThenRemove(src, dst string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		if err := copyTree(src, dst); err != nil {
			return err
		}
		if err := sameTree(src, dst); err != nil {
			return err
		}
		return os.RemoveAll(src)
	}
	if err := copyFile(src, dst, fi.Mode()); err != nil {
		return err
	}
	if err := sameFile(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		}
		return copyFile(path, target, info.Mode())
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm()|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// sameTree 比较两棵目录：文件数、相对路径、每个文件字节数。
func sameTree(a, b string) error {
	countA, bytesA, err := treeStat(a)
	if err != nil {
		return err
	}
	countB, bytesB, err := treeStat(b)
	if err != nil {
		return err
	}
	if countA != countB || bytesA != bytesB {
		return fmt.Errorf("复制后校验不一致：源 %d 个文件 %d 字节，副本 %d 个文件 %d 字节",
			countA, bytesA, countB, bytesB)
	}
	return nil
}

func treeStat(root string) (int, int64, error) {
	count := 0
	var size int64
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		count++
		size += info.Size()
		return nil
	})
	return count, size, err
}

func sameFile(a, b string) error {
	fa, err := os.Stat(a)
	if err != nil {
		return err
	}
	fb, err := os.Stat(b)
	if err != nil {
		return err
	}
	if fa.Size() != fb.Size() {
		return fmt.Errorf("复制后校验不一致：%s %d 字节，%s %d 字节", a, fa.Size(), b, fb.Size())
	}
	return nil
}

// DescribeMoved 把迁移结果整理成一行日志。
func DescribeMoved(moved []string) string {
	if len(moved) == 0 {
		return ""
	}
	if len(moved) > 6 {
		moved = append(moved[:6:6], fmt.Sprintf("…共 %d 项", len(moved)))
	}
	return strings.Join(moved, ", ")
}
