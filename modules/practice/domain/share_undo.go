// 分享保护点的撤销只生成逆操作。任何已被学习使用或修订的根都必须保留，不能用分享回执任意归档普通内容。
package domain

// UndoLibrary 接收一份普通内容首版和本库操作，返回归档版本或不可撤销原因。根号必须匹配分享内容摘要，任何子版本和已开练场次都阻止撤销。
func (ref ShareRef) UndoLibrary(rows []LibraryEvent) (LibraryEvent, error) {
	var root LibraryEvent
	for _, r := range rows {
		if r.Root != ref.ID {
			continue
		}
		if r.ID != ref.ID {
			return root, ExchangeIssue("导入内容已修订或开始学习，请保留原记录")
		}
		root = r
	}
	if root.Private() || root.Content == nil || ShareRoot("library", (ShareItem{Kind: "library", Library: root.Content}).Identified().Key) != ref.ID {
		return root, ExchangeIssue("内容库导入保护点尚未到达或不匹配")
	}
	return NewLibraryEvent(LibraryInput{Action: "save", ID: ShareRoot("undo-library", ref.ID), Parent: ref.ID, Content: root.Content, Archived: true}, root, ImportedAt)
}

// UndoSubject 接收本库模板与目标快照，返回可归档的未使用模板版本。模板已实例化时保留原目标与全部训练成果。
func (ref ShareRef) UndoSubject(rows []SubjectEdition, goals []Projection) (SubjectEdition, error) {
	var root SubjectEdition
	for _, g := range goals {
		if g.Goal.Template == "subject:"+ref.ID {
			return root, ExchangeIssue("导入模板已创建学习目标，请保留此批")
		}
	}
	for _, e := range rows {
		if e.Root != ref.ID {
			continue
		}
		if e.ID != ref.ID {
			return root, ExchangeIssue("导入模板有后续修订，请保留此批")
		}
		root = e
	}
	if root.ID == "" || ShareRoot("subject", (ShareItem{Kind: "subject", Subject: &root.Plan}).Identified().Key) != ref.ID {
		return root, ExchangeIssue("模板保护点尚未到达或不匹配")
	}
	root.ID, root.Parent, root.Seq, root.Archived = ShareRoot("undo-subject", ref.ID), root.ID, 2, true
	return root, root.Validate()
}

// UndoExercises 接收训练投影，返回仅隐藏本次首版的事件或错误。共享或修订的题目须单独核对，已经开始的训练可以继续查看原版。
func (ref ShareRef) UndoExercises(b DrillBoard) (DrillEvent, error) {
	for _, h := range b.Packs {
		if h.ID != ref.ID {
			continue
		}
		if h.Hidden || h.Head != h.ID {
			return DrillEvent{}, ExchangeIssue("题包已经单独整理，无法整包撤销")
		}
		for _, i := range h.Items {
			if i.Shared || i.Revised {
				return DrillEvent{}, ExchangeIssue("导入题目已修订或被另一题包使用")
			}
		}
		return b.Next(DrillCommand{ID: ShareRoot("undo-exercise", h.ID), Action: "pack_hide", Base: h.Head}, ImportedAt)
	}
	return DrillEvent{}, ExchangeIssue("题包保护点尚未同步")
}
