package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gorm.io/gorm"

	"jarvis-core/backend/internal/model"
)

const (
	// HandlerFileCleanupDateDir 定时任务 handler 名称。
	// 参数示例: {"folder":"feishu,other","retain_days":7}
	// folder 支持英文逗号分隔的多个单段目录名；每个 folder 独立清理其下过期的 YYYY/MM/DD 日目录树（含子文件）。
	HandlerFileCleanupDateDir = "file.cleanup.datedir"

	maxRetainDays = 3650
)

var (
	reYearDir  = regexp.MustCompile(`^\d{4}$`)
	reMonthDir = regexp.MustCompile(`^(0[1-9]|1[0-2])$`)
	reDayDir   = regexp.MustCompile(`^(0[1-9]|[12]\d|3[01])$`)
)

// DateDirCleanupParams 定时任务入参。
// Folder 可为单个名称，或英文逗号分隔的多个名称（如 "feishu,other"）。
type DateDirCleanupParams struct {
	Folder     string   `json:"folder"`
	RetainDays int      `json:"retain_days"`
	StorageID  int64    `json:"storage_id"`
	Folders    []string `json:"-"` // 解析后的 folder 列表（已 trim/去空/去重）
}

// DateDirCleanupFolderResult 单个 folder 的清理结果。
type DateDirCleanupFolderResult struct {
	Folder         string   `json:"folder"`
	DeletedDayDirs []string `json:"deleted_day_dirs"`
	DeletedDays    int      `json:"deleted_days"`
	PrunedDirs     []string `json:"pruned_dirs"`
	Errors         []string `json:"errors,omitempty"`
}

// DateDirCleanupResult 执行结果摘要（含各 folder 明细与汇总）。
type DateDirCleanupResult struct {
	Folder         string                       `json:"folder"`
	Folders        []string                     `json:"folders"`
	RetainDays     int                          `json:"retain_days"`
	CutoffDate     string                        `json:"cutoff_date"`
	StorageID      int64                        `json:"storage_id"`
	Results        []DateDirCleanupFolderResult `json:"results"`
	DeletedDayDirs []string                     `json:"deleted_day_dirs"`
	DeletedDays    int                          `json:"deleted_days"`
	PrunedDirs     []string                     `json:"pruned_dirs"`
	Errors         []string                     `json:"errors,omitempty"`
}

// ParseDateDirCleanupParams 解析并校验任务参数。
func ParseDateDirCleanupParams(raw string) (DateDirCleanupParams, error) {
	var p DateDirCleanupParams
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return p, fmt.Errorf("参数不能为空，需提供 folder 与 retain_days")
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return p, fmt.Errorf("参数 JSON 无效: %w", err)
	}
	folders, err := parseFolderList(p.Folder)
	if err != nil {
		return p, err
	}
	if p.RetainDays < 1 {
		return p, fmt.Errorf("retain_days 必须 >= 1")
	}
	if p.RetainDays > maxRetainDays {
		return p, fmt.Errorf("retain_days 不能超过 %d", maxRetainDays)
	}
	p.Folders = folders
	p.Folder = strings.Join(folders, ",")
	return p, nil
}

// parseFolderList 按英文逗号分割、trim、去空、去重，并校验每个单段 folder 名。
func parseFolderList(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("folder 不能为空")
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.Trim(strings.TrimSpace(part), "/\\")
		if name == "" {
			continue
		}
		if err := validateFolderName(name); err != nil {
			return nil, err
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("folder 不能为空")
	}
	return out, nil
}

func validateFolderName(folder string) error {
	folder = strings.Trim(strings.TrimSpace(folder), "/\\")
	if folder == "" {
		return fmt.Errorf("folder 不能为空")
	}
	if folder == "." || folder == ".." {
		return fmt.Errorf("folder 非法")
	}
	if strings.ContainsAny(folder, `/\`) || strings.Contains(folder, "..") {
		return fmt.Errorf("folder 不允许包含路径分隔符或 ..")
	}
	for _, r := range folder {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			continue
		}
		return fmt.Errorf("folder 仅允许字母、数字、下划线与连字符")
	}
	return nil
}

// CleanupExpiredDateDirs 清理各 folder 下早于 (今天 - retainDays) 的 YYYY/MM/DD 日期目录树（磁盘对象 + 文件表，含子文件）。
func (s *Service) CleanupExpiredDateDirs(ctx context.Context, params DateDirCleanupParams) (*DateDirCleanupResult, error) {
	folders := params.Folders
	if len(folders) == 0 {
		var err error
		folders, err = parseFolderList(params.Folder)
		if err != nil {
			return nil, err
		}
	}
	if params.RetainDays < 1 || params.RetainDays > maxRetainDays {
		return nil, fmt.Errorf("retain_days 必须在 1~%d 之间", maxRetainDays)
	}

	st, err := s.ResolveStorage(ctx, params.StorageID)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	cutoff := today.AddDate(0, 0, -params.RetainDays)

	result := &DateDirCleanupResult{
		Folder:     strings.Join(folders, ","),
		Folders:    append([]string(nil), folders...),
		RetainDays: params.RetainDays,
		CutoffDate: cutoff.Format("2006-01-02"),
		StorageID:  st.ID,
		Results:    make([]DateDirCleanupFolderResult, 0, len(folders)),
	}

	var folderErrs []string
	for _, folder := range folders {
		if err := ctx.Err(); err != nil {
			folderErrs = append(folderErrs, fmt.Sprintf("%s: %v", folder, err))
			result.Errors = append(result.Errors, err.Error())
			break
		}
		fr := s.cleanupOneFolder(ctx, st, folder, cutoff)
		result.Results = append(result.Results, fr)
		result.DeletedDayDirs = append(result.DeletedDayDirs, fr.DeletedDayDirs...)
		result.DeletedDays += fr.DeletedDays
		result.PrunedDirs = append(result.PrunedDirs, fr.PrunedDirs...)
		if len(fr.Errors) > 0 {
			result.Errors = append(result.Errors, fr.Errors...)
			folderErrs = append(folderErrs, fmt.Sprintf("%s(%s)", folder, strings.Join(fr.Errors, "; ")))
		}
	}

	if len(folderErrs) > 0 {
		return result, fmt.Errorf("日期目录清理存在失败: %s", strings.Join(folderErrs, " | "))
	}
	return result, nil
}

func (s *Service) cleanupOneFolder(ctx context.Context, st *model.SysStorage, folder string, cutoff time.Time) DateDirCleanupFolderResult {
	fr := DateDirCleanupFolderResult{Folder: folder}
	if err := validateFolderName(folder); err != nil {
		fr.Errors = append(fr.Errors, err.Error())
		return fr
	}

	folderRoot := NormalizeParentPath("/" + folder)
	dayDirs, err := s.collectExpiredDayDirs(ctx, st, folderRoot, cutoff)
	if err != nil {
		fr.Errors = append(fr.Errors, err.Error())
		return fr
	}

	touchedMonths := map[string]struct{}{}
	touchedYears := map[string]struct{}{}

	for _, dayPath := range dayDirs {
		if err := ctx.Err(); err != nil {
			fr.Errors = append(fr.Errors, err.Error())
			break
		}
		if err := s.assertSafeDayDirPath(folderRoot, dayPath, cutoff); err != nil {
			fr.Errors = append(fr.Errors, err.Error())
			continue
		}
		// 递归删除日目录下全部子文件/子目录（磁盘 + DB），再删日目录本身。
		if err := s.purgePathTree(ctx, st, folderRoot, dayPath, cutoff); err != nil {
			fr.Errors = append(fr.Errors, fmt.Sprintf("%s: %v", dayPath, err))
			continue
		}
		fr.DeletedDayDirs = append(fr.DeletedDayDirs, dayPath)
		fr.DeletedDays++

		parts := strings.Split(strings.Trim(dayPath, "/"), "/")
		if len(parts) == 4 {
			monthPath := NormalizeParentPath("/" + strings.Join(parts[:3], "/"))
			yearPath := NormalizeParentPath("/" + strings.Join(parts[:2], "/"))
			touchedMonths[monthPath] = struct{}{}
			touchedYears[yearPath] = struct{}{}
		}
	}

	for monthPath := range touchedMonths {
		if pruned, err := s.pruneEmptyDirIfNeeded(ctx, st, folderRoot, monthPath, "month"); err != nil {
			fr.Errors = append(fr.Errors, fmt.Sprintf("prune %s: %v", monthPath, err))
		} else if pruned {
			fr.PrunedDirs = append(fr.PrunedDirs, monthPath)
		}
	}
	for yearPath := range touchedYears {
		if pruned, err := s.pruneEmptyDirIfNeeded(ctx, st, folderRoot, yearPath, "year"); err != nil {
			fr.Errors = append(fr.Errors, fmt.Sprintf("prune %s: %v", yearPath, err))
		} else if pruned {
			fr.PrunedDirs = append(fr.PrunedDirs, yearPath)
		}
	}
	return fr
}

func (s *Service) collectExpiredDayDirs(ctx context.Context, st *model.SysStorage, folderRoot string, cutoff time.Time) ([]string, error) {
	seen := map[string]struct{}{}
	var out []string

	add := func(dayPath string, d time.Time) {
		if !d.Before(cutoff) {
			return
		}
		dayPath = NormalizeParentPath(dayPath)
		if _, ok := seen[dayPath]; ok {
			return
		}
		if err := s.assertSafeDayDirPath(folderRoot, dayPath, cutoff); err != nil {
			return
		}
		seen[dayPath] = struct{}{}
		out = append(out, dayPath)
	}

	years, err := s.stores.SysFile.ListDirsByParent(ctx, st.ID, folderRoot)
	if err != nil {
		return nil, err
	}
	for _, yearDir := range years {
		if !reYearDir.MatchString(yearDir.Name) {
			continue
		}
		expectedYear := NormalizeParentPath(folderRoot + "/" + yearDir.Name)
		if NormalizeParentPath(yearDir.Path) != expectedYear {
			continue
		}
		months, err := s.stores.SysFile.ListDirsByParent(ctx, st.ID, expectedYear)
		if err != nil {
			return nil, err
		}
		for _, monthDir := range months {
			if !reMonthDir.MatchString(monthDir.Name) {
				continue
			}
			expectedMonth := NormalizeParentPath(expectedYear + "/" + monthDir.Name)
			if NormalizeParentPath(monthDir.Path) != expectedMonth {
				continue
			}
			days, err := s.stores.SysFile.ListDirsByParent(ctx, st.ID, expectedMonth)
			if err != nil {
				return nil, err
			}
			for _, dayDir := range days {
				if !reDayDir.MatchString(dayDir.Name) {
					continue
				}
				expectedDay := NormalizeParentPath(expectedMonth + "/" + dayDir.Name)
				if NormalizeParentPath(dayDir.Path) != expectedDay {
					continue
				}
				d, err := time.ParseInLocation("2006/01/02", yearDir.Name+"/"+monthDir.Name+"/"+dayDir.Name, cutoff.Location())
				if err != nil {
					continue
				}
				add(expectedDay, d)
			}
		}
	}

	if st.Type == model.StorageTypeLocal {
		localDays, err := s.scanLocalExpiredDayDirs(st, folderRoot, cutoff)
		if err != nil {
			return nil, err
		}
		for _, item := range localDays {
			add(item.path, item.date)
		}
	}

	return out, nil
}

type localDayDir struct {
	path string
	date time.Time
}

func (s *Service) scanLocalExpiredDayDirs(st *model.SysStorage, folderRoot string, cutoff time.Time) ([]localDayDir, error) {
	engine := NewEngine(s.cfg, st)
	root := engine.LocalRoot()
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("本地存储根目录为空，拒绝清理")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	folderRel := strings.Trim(folderRoot, "/")
	folderAbs, err := safeJoinUnderRoot(absRoot, folderRel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(folderAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}

	var out []localDayDir
	yearEntries, err := os.ReadDir(folderAbs)
	if err != nil {
		return nil, err
	}
	for _, yearEnt := range yearEntries {
		if !yearEnt.IsDir() || !reYearDir.MatchString(yearEnt.Name()) {
			continue
		}
		yearAbs := filepath.Join(folderAbs, yearEnt.Name())
		monthEntries, err := os.ReadDir(yearAbs)
		if err != nil {
			continue
		}
		for _, monthEnt := range monthEntries {
			if !monthEnt.IsDir() || !reMonthDir.MatchString(monthEnt.Name()) {
				continue
			}
			monthAbs := filepath.Join(yearAbs, monthEnt.Name())
			dayEntries, err := os.ReadDir(monthAbs)
			if err != nil {
				continue
			}
			for _, dayEnt := range dayEntries {
				if !dayEnt.IsDir() || !reDayDir.MatchString(dayEnt.Name()) {
					continue
				}
				d, err := time.ParseInLocation("2006/01/02", yearEnt.Name()+"/"+monthEnt.Name()+"/"+dayEnt.Name(), cutoff.Location())
				if err != nil || !d.Before(cutoff) {
					continue
				}
				dayPath := NormalizeParentPath(folderRoot + "/" + yearEnt.Name() + "/" + monthEnt.Name() + "/" + dayEnt.Name())
				out = append(out, localDayDir{path: dayPath, date: d})
			}
		}
	}
	return out, nil
}

// assertSafeDayDirPath 校验目标必须是 folder 下恰好三级 YYYY/MM/DD，且日期严格早于 cutoff。
func (s *Service) assertSafeDayDirPath(folderRoot, targetPath string, cutoff time.Time) error {
	folderRoot = NormalizeParentPath(folderRoot)
	targetPath = NormalizeParentPath(targetPath)
	if folderRoot == "" || folderRoot == "/" {
		return fmt.Errorf("禁止清理存储根目录")
	}
	if targetPath == "" || targetPath == "/" {
		return fmt.Errorf("禁止清理根路径")
	}
	if targetPath == folderRoot {
		return fmt.Errorf("禁止直接删除 folder 根: %s", folderRoot)
	}
	if strings.Contains(targetPath, "..") || strings.Contains(folderRoot, "..") {
		return fmt.Errorf("路径含非法段: %s", targetPath)
	}
	prefix := folderRoot + "/"
	if !strings.HasPrefix(targetPath+"/", prefix) {
		return fmt.Errorf("路径越界: %s 不在 %s 下", targetPath, folderRoot)
	}
	rel := strings.TrimPrefix(targetPath, prefix)
	parts := strings.Split(rel, "/")
	if len(parts) != 3 || !reYearDir.MatchString(parts[0]) || !reMonthDir.MatchString(parts[1]) || !reDayDir.MatchString(parts[2]) {
		return fmt.Errorf("仅允许删除 YYYY/MM/DD 日期目录: %s", targetPath)
	}
	d, err := time.ParseInLocation("2006/01/02", parts[0]+"/"+parts[1]+"/"+parts[2], cutoff.Location())
	if err != nil {
		return fmt.Errorf("日期无效: %s", targetPath)
	}
	if !d.Before(cutoff) {
		return fmt.Errorf("禁止删除未过期目录: %s (cutoff=%s)", targetPath, cutoff.Format("2006-01-02"))
	}
	return nil
}

func pathUnderOrEqual(parent, child string) bool {
	parent = NormalizeParentPath(parent)
	child = NormalizeParentPath(child)
	if parent == "/" {
		return true
	}
	return child == parent || strings.HasPrefix(child, parent+"/")
}

func safeJoinUnderRoot(absRoot, rel string) (string, error) {
	absRoot = filepath.Clean(absRoot)
	rel = strings.Trim(strings.ReplaceAll(rel, "\\", "/"), "/")
	if rel == "" || rel == "." || strings.Contains(rel, "..") {
		return "", fmt.Errorf("非法相对路径")
	}
	full := filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(rel)))
	sep := string(os.PathSeparator)
	if full != absRoot && !strings.HasPrefix(full, absRoot+sep) {
		return "", fmt.Errorf("路径穿越: %s", rel)
	}
	return full, nil
}

// purgePathTree 与 deleteDirTree 同序彻底删除日目录树：
// 1) ListByPathPrefix 拉取日目录及全部子孙（文件+子目录）
// 2) 逐个删除文件对象（磁盘/OSS）
// 3) 本地再 RemoveAll 日目录，兜底 DB 未登记的磁盘孤儿
// 4) 批量删除 sys_file 中该子树全部记录（含子目录与日目录自身）
// 删除前再次校验 dayPath 仍为过期日目录；每条记录必须仍在该日目录子树内。
func (s *Service) purgePathTree(ctx context.Context, st *model.SysStorage, folderRoot, dayPath string, cutoff time.Time) error {
	dayPath = NormalizeParentPath(dayPath)
	if err := s.assertSafeDayDirPath(folderRoot, dayPath, cutoff); err != nil {
		return err
	}

	rows, err := s.stores.SysFile.ListByPathPrefix(ctx, st.ID, dayPath)
	if err != nil {
		return err
	}
	engine := NewEngine(s.cfg, st)

	for _, row := range rows {
		rowPath := NormalizeParentPath(row.Path)
		if !pathUnderOrEqual(dayPath, rowPath) {
			return fmt.Errorf("拒绝删除越界记录: %s (day=%s)", rowPath, dayPath)
		}
		if row.IsDir() {
			continue
		}
		objectKey := strings.TrimLeft(strings.TrimSpace(row.Path), "/")
		if objectKey == "" {
			continue
		}
		// 对象 key 也必须落在日目录前缀下，防止异常 path 越权。
		if !strings.HasPrefix(objectKey, strings.Trim(dayPath, "/")+"/") && objectKey != strings.Trim(dayPath, "/") {
			return fmt.Errorf("拒绝删除越界对象: %s", objectKey)
		}
		if err := engine.DeleteObject(ctx, objectKey); err != nil && !osIsNotExist(err) {
			return err
		}
	}

	if st.Type == model.StorageTypeLocal {
		if err := s.removeLocalDirSafe(engine, dayPath); err != nil && !osIsNotExist(err) {
			return err
		}
	}

	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		rowPath := NormalizeParentPath(row.Path)
		if !pathUnderOrEqual(dayPath, rowPath) {
			return fmt.Errorf("拒绝删除越界 DB 记录: %s", rowPath)
		}
		ids = append(ids, strconv.FormatInt(row.ID, 10))
	}
	return s.stores.SysFile.DeleteByIDs(ctx, ids)
}

func (s *Service) removeLocalDirSafe(engine *Engine, dirPath string) error {
	root := engine.LocalRoot()
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("本地存储根目录为空")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	prefix := strings.Trim(strings.TrimSpace(dirPath), "/")
	if prefix == "" {
		return fmt.Errorf("拒绝删除空前缀")
	}
	full, err := safeJoinUnderRoot(absRoot, prefix)
	if err != nil {
		return err
	}
	return os.RemoveAll(full)
}

// pruneEmptyDirIfNeeded 仅剪枝 folder 命名空间内的空年/月目录，绝不触及 folder 根或无关目录。
func (s *Service) pruneEmptyDirIfNeeded(ctx context.Context, st *model.SysStorage, folderRoot, dirPath, kind string) (bool, error) {
	dirPath = NormalizeParentPath(dirPath)
	folderRoot = NormalizeParentPath(folderRoot)
	if dirPath == folderRoot || dirPath == "/" {
		return false, nil
	}
	if !strings.HasPrefix(dirPath+"/", folderRoot+"/") {
		return false, fmt.Errorf("剪枝路径越界: %s", dirPath)
	}
	rel := strings.TrimPrefix(dirPath, folderRoot+"/")
	parts := strings.Split(rel, "/")
	switch kind {
	case "month":
		if len(parts) != 2 || !reYearDir.MatchString(parts[0]) || !reMonthDir.MatchString(parts[1]) {
			return false, fmt.Errorf("仅允许剪枝 YYYY/MM: %s", dirPath)
		}
	case "year":
		if len(parts) != 1 || !reYearDir.MatchString(parts[0]) {
			return false, fmt.Errorf("仅允许剪枝 YYYY: %s", dirPath)
		}
	default:
		return false, fmt.Errorf("未知剪枝类型: %s", kind)
	}

	n, err := s.stores.SysFile.CountByParentPath(ctx, st.ID, dirPath)
	if err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}

	if st.Type == model.StorageTypeLocal {
		engine := NewEngine(s.cfg, st)
		absRoot, err := filepath.Abs(engine.LocalRoot())
		if err != nil {
			return false, err
		}
		full, err := safeJoinUnderRoot(absRoot, strings.Trim(dirPath, "/"))
		if err != nil {
			return false, err
		}
		entries, err := os.ReadDir(full)
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
		if err == nil && len(entries) > 0 {
			return false, nil
		}
		if err == nil {
			_ = os.Remove(full) // 仅删空目录本身，不用 RemoveAll
		}
	}

	row, err := s.stores.SysFile.GetByPath(ctx, st.ID, dirPath)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return true, nil
		}
		return false, err
	}
	if err := s.stores.SysFile.DeleteByIDs(ctx, []string{strconv.FormatInt(row.ID, 10)}); err != nil {
		return false, err
	}
	return true, nil
}
