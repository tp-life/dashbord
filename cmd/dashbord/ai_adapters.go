package main

import (
	"context"
	"errors"

	ai "github.com/tp-life/workbench/ai"

	assetsmod "github.com/tp-life/dashbord/modules/assets"
	booksmod "github.com/tp-life/dashbord/modules/books"
	"github.com/tp-life/dashbord/modules/codelab"
	collectmod "github.com/tp-life/dashbord/modules/collect"
	"github.com/tp-life/dashbord/modules/hot"
	"github.com/tp-life/dashbord/modules/market"
	"github.com/tp-life/dashbord/modules/practice"
	"github.com/tp-life/dashbord/modules/projects"
	"github.com/tp-life/dashbord/modules/rss"
	"github.com/tp-life/dashbord/modules/schedule"
)

// Standalone modules declare their own small LLM request/result types so they never import the
// kernel's ai package; llmBridge turns the shared kernel ai.Service into each module's interface.
type llmBridge[Req, Res any] struct {
	svc           *ai.Service
	notConfigured error // returned when svc is nil (nil: a generic error)
	toReq         func(Req) ai.Request
	toRes         func(ai.Result) Res
}

func (b llmBridge[Req, Res]) Configured() bool { return b.svc != nil && b.svc.Configured() }

func (b llmBridge[Req, Res]) Stream(ctx context.Context, req Req, onDelta func(string)) (Res, error) {
	var zero Res
	if b.svc == nil {
		if b.notConfigured != nil {
			return zero, b.notConfigured
		}
		return zero, errors.New("未配置 AI 服务")
	}
	res, err := b.svc.Stream(ctx, b.toReq(req), onDelta)
	if err != nil {
		return zero, err
	}
	return b.toRes(res), nil
}

// Complete is Stream without callbacks (schedule's PlannerLLM shape).
func (b llmBridge[Req, Res]) Complete(ctx context.Context, req Req) (Res, error) {
	return b.Stream(ctx, req, nil)
}

// textMessages converts a module's text-only chat turns.
func textMessages[M any](in []M, roleContent func(M) (string, string)) []ai.Message {
	out := make([]ai.Message, len(in))
	for i, m := range in {
		out[i].Role, out[i].Content = roleContent(m)
	}
	return out
}

func aiProjects(svc *ai.Service) llmBridge[projects.LLMRequest, projects.LLMResult] {
	return llmBridge[projects.LLMRequest, projects.LLMResult]{svc: svc,
		toReq: func(r projects.LLMRequest) ai.Request {
			return ai.Request{System: r.System, MaxTokens: r.MaxTokens, Messages: textMessages(r.Messages, func(m projects.LLMMessage) (string, string) { return m.Role, m.Content })}
		},
		toRes: func(r ai.Result) projects.LLMResult { return projects.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

func aiMarket(svc *ai.Service) llmBridge[market.LLMRequest, market.LLMResult] {
	return llmBridge[market.LLMRequest, market.LLMResult]{svc: svc,
		toReq: func(r market.LLMRequest) ai.Request {
			return ai.Request{System: r.System, Messages: textMessages(r.Messages, func(m market.LLMMessage) (string, string) { return m.Role, m.Content })}
		},
		toRes: func(r ai.Result) market.LLMResult { return market.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

func aiHot(svc *ai.Service) llmBridge[hot.LLMRequest, hot.LLMResult] {
	return llmBridge[hot.LLMRequest, hot.LLMResult]{svc: svc,
		toReq: func(r hot.LLMRequest) ai.Request {
			return ai.Request{System: r.System, Messages: textMessages(r.Messages, func(m hot.LLMMessage) (string, string) { return m.Role, m.Content })}
		},
		toRes: func(r ai.Result) hot.LLMResult { return hot.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

func aiSchedule(svc *ai.Service) llmBridge[schedule.LLMRequest, schedule.LLMResult] {
	return llmBridge[schedule.LLMRequest, schedule.LLMResult]{svc: svc,
		toReq: func(r schedule.LLMRequest) ai.Request {
			return ai.Request{System: r.System, MaxTokens: r.MaxTokens, Messages: textMessages(r.Messages, func(m schedule.LLMMessage) (string, string) { return m.Role, m.Content })}
		},
		toRes: func(r ai.Result) schedule.LLMResult { return schedule.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

func aiPractice(svc *ai.Service) llmBridge[practice.LLMRequest, practice.LLMResult] {
	return llmBridge[practice.LLMRequest, practice.LLMResult]{svc: svc, notConfigured: practice.ErrAINotConfigured,
		toReq: func(r practice.LLMRequest) ai.Request {
			return ai.Request{System: r.System, MaxTokens: r.MaxTokens, Messages: textMessages(r.Messages, func(m practice.LLMMessage) (string, string) { return m.Role, m.Content })}
		},
		toRes: func(r ai.Result) practice.LLMResult { return practice.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

func aiCodelab(svc *ai.Service) llmBridge[codelab.LLMRequest, codelab.LLMResult] {
	return llmBridge[codelab.LLMRequest, codelab.LLMResult]{svc: svc, notConfigured: codelab.ErrAINotConfigured,
		toReq: func(r codelab.LLMRequest) ai.Request {
			return ai.Request{System: r.System, MaxTokens: r.MaxTokens, Messages: textMessages(r.Messages, func(m codelab.LLMMessage) (string, string) { return m.Role, m.Content })}
		},
		toRes: func(r ai.Result) codelab.LLMResult { return codelab.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

func aiBooks(svc *ai.Service) llmBridge[booksmod.LLMRequest, booksmod.LLMResult] {
	return llmBridge[booksmod.LLMRequest, booksmod.LLMResult]{svc: svc, notConfigured: booksmod.ErrAINotConfigured,
		toReq: func(r booksmod.LLMRequest) ai.Request {
			return ai.Request{System: r.System, Messages: textMessages(r.Messages, func(m booksmod.LLMMessage) (string, string) { return m.Role, m.Content })}
		},
		toRes: func(r ai.Result) booksmod.LLMResult { return booksmod.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

func aiCollect(svc *ai.Service) llmBridge[collectmod.LLMRequest, collectmod.LLMResult] {
	return llmBridge[collectmod.LLMRequest, collectmod.LLMResult]{svc: svc, notConfigured: collectmod.ErrAINotConfigured,
		toReq: func(r collectmod.LLMRequest) ai.Request {
			msgs := make([]ai.Message, len(r.Messages))
			for i, m := range r.Messages {
				msgs[i] = ai.Message{Role: m.Role, Content: m.Content, Images: make([]ai.ImagePart, len(m.Images))}
				for j, img := range m.Images {
					msgs[i].Images[j] = ai.ImagePart{MediaType: img.MediaType, Base64Data: img.Base64Data}
				}
			}
			return ai.Request{System: r.System, Messages: msgs}
		},
		toRes: func(r ai.Result) collectmod.LLMResult { return collectmod.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

func aiAssets(svc *ai.Service) llmBridge[assetsmod.LLMRequest, assetsmod.LLMResult] {
	return llmBridge[assetsmod.LLMRequest, assetsmod.LLMResult]{svc: svc, notConfigured: assetsmod.ErrAINotConfigured,
		toReq: func(r assetsmod.LLMRequest) ai.Request {
			msgs := make([]ai.Message, len(r.Messages))
			for i, m := range r.Messages {
				msgs[i] = ai.Message{Role: m.Role, Content: m.Content, Images: make([]ai.ImagePart, len(m.Images))}
				for j, img := range m.Images {
					msgs[i].Images[j] = ai.ImagePart{MediaType: img.MediaType, Base64Data: img.Base64Data}
				}
			}
			return ai.Request{System: r.System, MaxTokens: r.MaxTokens, Messages: msgs}
		},
		toRes: func(r ai.Result) assetsmod.LLMResult { return assetsmod.LLMResult{Text: r.Text, Model: r.Model} },
	}
}

// rssAI adds speech-to-text (video subtitles) to the chat bridge.
type rssAI struct {
	llmBridge[rss.LLMRequest, rss.LLMResult]
}

func aiRSS(svc *ai.Service) rssAI {
	return rssAI{llmBridge[rss.LLMRequest, rss.LLMResult]{svc: svc, notConfigured: rss.ErrAINotConfigured,
		toReq: func(r rss.LLMRequest) ai.Request {
			return ai.Request{System: r.System, MaxTokens: r.MaxTokens, Messages: textMessages(r.Messages, func(m rss.LLMMessage) (string, string) { return m.Role, m.Content })}
		},
		toRes: func(r ai.Result) rss.LLMResult { return rss.LLMResult{Text: r.Text, Model: r.Model} },
	}}
}

func (a rssAI) ASRConfigured() bool { return a.svc != nil && a.svc.ASRConfigured() }

func (a rssAI) TranscribeFile(ctx context.Context, path, lang string) ([]rss.ASRSegment, string, error) {
	if a.svc == nil {
		return nil, "", rss.ErrASRNotConfigured
	}
	segs, outLang, err := a.svc.TranscribeFile(ctx, path, lang)
	if err != nil {
		if errors.Is(err, ai.ErrASRNotConfigured) {
			return nil, "", rss.ErrASRNotConfigured
		}
		return nil, "", err
	}
	out := make([]rss.ASRSegment, len(segs))
	for i, s := range segs {
		out[i] = rss.ASRSegment{Start: s.Start, End: s.End, Text: s.Text}
	}
	return out, outLang, nil
}

// notesAI is notes' (system, user) → (text, model) completion shape.
type notesAI struct{ svc *ai.Service }

func aiNotes(svc *ai.Service) notesAI { return notesAI{svc: svc} }

func (a notesAI) Configured() bool { return a.svc != nil && a.svc.Configured() }

func (a notesAI) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, string, error) {
	if a.svc == nil {
		return "", "", errors.New("未配置 AI 服务")
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: systemPrompt, Messages: []ai.Message{{Role: "user", Content: userPrompt}}, MaxTokens: 4096}, nil)
	if err != nil {
		return "", "", err
	}
	return res.Text, res.Model, nil
}

// githubAI is the github module's one-shot TextSummarizer.
type githubAI struct{ svc *ai.Service }

func aiGitHub(svc *ai.Service) githubAI { return githubAI{svc: svc} }

func (a githubAI) Summarize(ctx context.Context, system, prompt string) (string, error) {
	if a.svc == nil {
		return "", errors.New("未配置 AI 服务")
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: system, Messages: []ai.Message{{Role: "user", Content: prompt}}}, nil)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}
