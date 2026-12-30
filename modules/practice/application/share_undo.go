// 整包撤销按原生批次读取保护点，任何类别存在后续引用时全部回滚。用户仍可在原入口单独整理各类历史。
package application

import (
	"time"

	"dashbord/modules/practice/domain"
)

// UndoShare 接收当前写事务、本人选中的不可变回执编号和检查时刻，返回逆操作回执或冲突原因。
// 防止不同设备重复撤销。合入时只重放已经生成的事实，绝不根据另一端传来的回执主动发起操作。
func UndoShare(repo ShareRepository, id string, now time.Time) (ShareResult, error) {
	var zero ShareResult
	board, err := repo.DrillBoard()
	if err != nil {
		return zero, err
	}
	if board.CheckTopicAccess(now) != nil {
		return zero, domain.ExchangeIssue("考试中或训练记录未齐，无法撤销")
	}
	if id == "" {
		return zero, domain.ExchangeIssue("请选择分享保护点")
	}
	receipts, err := repo.ShareReceipts(id)
	if err != nil {
		return zero, err
	}
	if len(receipts) != 1 || receipts[0].Undo != "" {
		return zero, domain.ExchangeIssue("所选导入记录已经失效")
	}
	undo := (domain.ShareReceipt{Undo: id}).Sealed()
	prior, err := repo.ShareReceipts(undo.ID)
	if err != nil {
		return zero, err
	}
	if len(prior) > 0 {
		return ShareResult{Receipt: &undo, Replayed: true}, nil
	}
	for _, ref := range receipts[0].Refs {
		if err = undoPart(repo, board, ref); err != nil {
			return zero, err
		}
	}
	if err = repo.AppendShare(undo); err != nil {
		return zero, err
	}
	return ShareResult{Receipt: &undo}, nil
}

// undoPart 接收事务端口、已获准查看的训练状态及单个引用，返回当前类别的撤销结果错误。由外层统一提交，不在子步骤刷新页面。
func undoPart(repo ShareRepository, b domain.DrillBoard, ref domain.ShareRef) error {
	switch ref.Kind {
	case "library":
		rows, err := repo.LibraryRows("")
		if err != nil {
			return err
		}
		e, err := ref.UndoLibrary(rows)
		if err != nil {
			return err
		}
		return repo.AppendLibrary(e)
	case "subject":
		rows, err := repo.SubjectRows("")
		if err != nil {
			return err
		}
		goals, err := repo.StudyGoals()
		if err != nil {
			return err
		}
		e, err := ref.UndoSubject(rows, goals)
		if err != nil {
			return err
		}
		return repo.AppendSubject(e)
	case "exercise":
		e, err := ref.UndoExercises(b)
		if err != nil {
			return err
		}
		return repo.AppendDrill(e)
	case "route":
		goals, err := repo.StudyGoals()
		if err != nil {
			return err
		}
		history, err := routeHistory(repo, goals)
		if err != nil {
			return err
		}
		for _, p := range history {
			if p.ID != ref.ID {
				continue
			}
			if p.Undone {
				return domain.ExchangeIssue("路线已单独撤销，请按类别整理")
			}
			if p.Reason != "" {
				return domain.ExchangeIssue(p.Reason)
			}
			return repo.AppendRouteRevision(p.Undo)
		}
	case "card":
		history, err := ExchangeCards(repo, "history", "", "", "", nil, nil)
		if err != nil {
			return err
		}
		for _, p := range history.History {
			if p.ID != ref.ID {
				continue
			}
			if p.Undone {
				return domain.ExchangeIssue("卡片已单独撤销，请按类别整理")
			}
			_, err = ExchangeCards(repo, "undo", "", "", ref.ID, nil, nil)
			return err
		}
	case "material":
		history, err := ExchangeMaterials(repo, "history", nil, nil, nil, "", "")
		if err != nil {
			return err
		}
		for _, p := range history.Batches {
			if p.ID != ref.ID {
				continue
			}
			if p.Undone {
				return domain.ExchangeIssue("书目已单独撤销，请按类别整理")
			}
			_, err = ExchangeMaterials(repo, "undo", nil, nil, nil, "", ref.ID)
			return err
		}
	}
	return domain.ExchangeIssue("部分保护点尚未到达，请完成同步再试")
}
