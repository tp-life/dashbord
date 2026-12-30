// 本地产物回收只处理本机归档，文件与记录均不进入同步或跨设备备份。
package deployer

import (
	"dashbord/modules/deploy/records"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"

	"dashbord/modules/deploy/model"
)

// retainProject 在部署开始时保护项目的所有版本，避免另一个实例刚构建完就删除传输中的包。
// 参数 p 为部署项目指针。返回结束时调用一次的释放函数，无错误返回，清理失败仅记录日志。
func (e *Engine) retainProject(p *records.Project) func() {
	e.archiveMu.Lock()
	if e.activeProjects == nil {
		e.activeProjects = make(map[string]int)
		e.pendingPrune = make(map[string]bool)
	}
	e.activeProjects[p.ID]++
	e.archiveMu.Unlock()
	return func() {
		e.archiveMu.Lock()
		defer e.archiveMu.Unlock()
		e.activeProjects[p.ID]--
		if e.activeProjects[p.ID] == 0 {
			delete(e.activeProjects, p.ID)
			if e.pendingPrune[p.ID] {
				delete(e.pendingPrune, p.ID)
				e.pruneLocked(p)
			}
		}
	}
}

// archive 将已打包的本地产物登记到项目，构建、上传、路径导入共用此入口。
// 参数 p 为项目指针，a 为产物值。返回保存结果及数据库错误，回收失败不能诱发重复上传。
func (e *Engine) archive(p *records.Project, a deploymodel.Artifact) (*deploymodel.Artifact, error) {
	e.archiveMu.Lock()
	defer e.archiveMu.Unlock()
	saved, err := e.Store.CreateArtifact(a)
	if err == nil && e.activeProjects[p.ID] > 0 {
		e.pendingPrune[p.ID] = true
	} else if err == nil {
		e.pruneLocked(p)
	}
	return saved, err
}

// pruneLocked 按项目保留最近的未钉选版本。参数 p 为项目指针，无返回值，异常记录到本机日志。
// 调用者持有 archiveMu，只在短暂的元数据操作期间串行，打包、构建与网络传输保持并行。
func (e *Engine) pruneLocked(p *records.Project) {
	if p.KeepReleases <= 0 || e.ArtifactsDir == "" || !filepath.IsLocal(p.ID) || filepath.Base(p.ID) != p.ID || p.ID == "." {
		return
	}
	list, err := e.Store.ListArtifacts(p.ID)
	if err != nil {
		log.Printf("读取本地产物失败: %v", err)
		return
	}
	// 仅处理登记过的直接子文件，跳过符号链接项目目录、外部路径及未登记的临时包。
	dir := filepath.Join(e.ArtifactsDir, p.ID)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		log.Printf("打开产物目录失败: %v", err)
		return
	}
	defer root.Close()
	keep := p.KeepReleases
	for _, a := range list {
		if a.Pinned {
			continue
		}
		if keep > 0 {
			keep--
			continue
		}
		if a.Protection != "" {
			continue
		}
		name := filepath.Base(a.FilePath)
		if filepath.Join(dir, name) != a.FilePath || !strings.HasSuffix(name, ".tar.gz") {
			continue
		}
		// 数据库先原子复核钉选、排序和路径。删除失败宁可保留孤立文件，也不能让有效记录指向已删包。
		removed, err := e.Store.DeleteExpiredArtifact(a, p.KeepReleases)
		if err == nil && removed {
			err = root.Remove(name)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("回收本地产物 %s 失败: %v", a.ID, err)
		}
	}
}

// RetainBatch 接收 p（批量部署项目），返回仅调用一次的释放函数，无错误。
// 首个架构打包后可能还有其他架构尚未构建，不能仅靠单个实例开始传输时的计数保护前面的包。
func (e *Engine) RetainBatch(p *records.Project) func() { return e.retainProject(p) }

// ArtifactList 接收 project（项目标识），返回本机归档列表及保护提示或读取错误。
// 复用引擎互斥锁中的使用计数，界面预览不构成授权，真正删除时重新判定。
func (e *Engine) ArtifactList(project string) ([]deploymodel.Artifact, error) {
	e.archiveMu.Lock()
	defer e.archiveMu.Unlock()
	list, err := e.Store.ListArtifacts(project)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Protection == "" {
			if e.activeProjects[project] > 0 {
				list[i].Protection = "项目正在发布"
			} else if _, _, ok := e.archiveLocation(list[i]); !ok {
				list[i].Protection = "归档路径需要人工核对"
			}
		}
	}
	return list, nil
}

// archiveLocation 接收 a（本机归档），返回项目目录、直接子文件名和可清理标记，无错误。
// 只允许归档根内的普通项目目录，历史外部路径、符号链接目录或非归档文件均留给人工核对。
func (e *Engine) archiveLocation(a deploymodel.Artifact) (string, string, bool) {
	dir, name := filepath.Join(e.ArtifactsDir, a.ProjectID), filepath.Base(a.FilePath)
	if e.ArtifactsDir == "" || !filepath.IsLocal(a.ProjectID) || filepath.Base(a.ProjectID) != a.ProjectID || a.ProjectID == "." || filepath.Join(dir, name) != a.FilePath || !strings.HasSuffix(name, ".tar.gz") {
		return "", "", false
	}
	info, err := os.Lstat(dir)
	return dir, name, err == nil && info.IsDir()
}

// RemoveArtifact 接收 id（用户确认的归档标识），返回占用、路径、仓储或清理错误。
// 手动删除与批量构建共享互斥区。先复核并移除记录，再通过受限目录删除同一文件，禁止裸路径删除。
func (e *Engine) RemoveArtifact(id string) error {
	e.archiveMu.Lock()
	defer e.archiveMu.Unlock()
	a, err := e.Store.GetArtifact(id)
	if err != nil {
		return err
	}
	if e.activeProjects[a.ProjectID] > 0 {
		return errors.New("项目正在发布，请结束后再清理")
	}
	dir, name, ok := e.archiveLocation(*a)
	if !ok {
		return errors.New("归档路径需要人工核对")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	removed, err := e.Store.DeleteArtifact(id)
	if err != nil {
		return err
	}
	if removed.FilePath != a.FilePath || removed.ProjectID != a.ProjectID {
		return errors.New("归档记录已变化，文件保留待核对")
	}
	if err = root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("归档登记已移除，本机文件未清理，请检查目录权限")
	}
	return nil
}
