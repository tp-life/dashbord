// 批次暂存属于部署执行器。副本仅在本批执行期间保留，不登记到产物库，不进入同步、回执或备份。
package deployer

import (
	"context"
	"os"

	"dashbord/modules/deploy/domain/delivery"
	"dashbord/modules/deploy/model"
)

// waveFile 将临时文件与核验时的原始归档证据绑定，避免使用临时路径重新计算原始记录摘要。
type waveFile struct {
	proof   ReviewedSource
	archive *deploymodel.Artifact
}

// WaveTransfers 保存本批独占的临时包和已确认的平台映射。同包只复制一次，各目标独立打开文件读取。
// 构造完成后只读，调度器必须等待本批全部协程退出才能清理，避免提前删除同批仍在传输的文件。
type WaveTransfers struct {
	platforms map[string]string
	files     map[string]waveFile
}

// PrepareWaveTransfers 接收 ctx（context.Context，批次期限）、project（string，项目标识）、
// packages（平台到包编号的映射）与 verified（整批预检冻结的归档证据）。返回当前批次的只读副本集合或错误。
// 上一批观察可能持续数分钟。重新核对全部所需包后才允许启动第一台，避免后面的包损坏导致本批只发布一部分。
// 按包读取独立记录，不持有数据库事务等待文件复制。任一失败均清理本轮已准备的文件。
func (e *Engine) PrepareWaveTransfers(ctx context.Context, project string, packages map[string]string, verified map[string]ReviewedSource) (*WaveTransfers, error) {
	wave := &WaveTransfers{platforms: make(map[string]string), files: make(map[string]waveFile)}
	ready := false
	// 无参数或返回值。失败和取消均由构造者清理，只有完整成功后才将临时文件的所有权交给调度器。
	defer func() {
		if !ready {
			wave.Close()
		}
	}()
	for platform, id := range packages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		proof, ok := verified[id]
		if !ok || proof.Build || id == "" || proof.ArtifactID != id || platform == "" {
			return nil, delivery.ErrReviewRequired
		}
		// 通用归档可以覆盖不同操作系统。复用同一份字节时仍须确认每个平台都在允许范围内。
		if file, exists := wave.files[id]; exists {
			frozen := file.archive
			if err := delivery.ValidateArtifact(project, platform, frozen.ProjectID, frozen.Arch, frozen.Version); err != nil {
				return nil, err
			}
		} else {
			a, err := e.Store.GetArtifact(id)
			if err != nil || a == nil || verifyReviewedPackage(WithReviewedSource(ctx, proof), a) != nil {
				return nil, delivery.ErrReviewRequired
			}
			frozen, err := preparePackageTransfer(ctx, a, project, platform)
			if err != nil {
				return nil, err
			}
			wave.files[id] = waveFile{proof: proof, archive: frozen}
		}
		wave.platforms[platform] = id
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ready = true
	return wave, nil
}

// transfer 接收 ctx（context.Context，当前实例的已确认来源）、a（*deploymodel.Artifact，锁内重读的记录）
// 和 project、platform（string，执行目标）。返回只供读取的临时包或失效错误。不能回退为临时重选本机归档。
func (w *WaveTransfers) transfer(ctx context.Context, a *deploymodel.Artifact, project, platform string) (*deploymodel.Artifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a == nil || a.ID == "" || w.platforms[platform] != a.ID {
		return nil, delivery.ErrReviewRequired
	}
	// 实例锁内已核对原记录，仍须比对副本所绑定的完整证据，防止同号不同来源的副本混入。
	file, exists := w.files[a.ID]
	proof, ok := ctx.Value(reviewedSourceKey{}).(ReviewedSource)
	if !exists || !ok || file.archive.ProjectID != project || !file.proof.Matches(proof) {
		return nil, delivery.ErrReviewRequired
	}
	return file.archive, nil
}

// Close 无参数或返回值。仅在本批无人读取时调用，重复清理安全。移除失败不改变已经发生的发布结果。
func (w *WaveTransfers) Close() {
	if w == nil {
		return
	}
	for _, file := range w.files {
		_ = os.Remove(file.archive.FilePath)
	}
	clear(w.files)
	clear(w.platforms)
}
