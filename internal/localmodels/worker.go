package localmodels

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// voiceManifestEntry 保存内置音色的参考文本及语言。
type voiceManifestEntry struct {
	Language   string `json:"language"`
	Transcript string `json:"transcript"`
}

// workerSpeechReq 描述仅在回环接口上传送的合成请求。
type workerSpeechReq struct {
	Model          string `json:"model"`
	Input          string `json:"input"`
	Voice          string `json:"voice"`
	Language       string `json:"language,omitempty"`
	ResponseFormat string `json:"response_format,omitempty"`
}

// synthJob 携带请求上下文、优先级和独立响应通道。
type synthJob struct {
	ctx      context.Context
	text     string
	voice    string
	lang     string
	priority int // 当前句或试听为一，后台预取为零。
	resultCh chan synthResult
}

// synthResult 返回音频或单次推理错误。
type synthResult struct {
	wav []byte
	err error
}

// synthScheduler 串行调用原生引擎，前台朗读优先于预取。
type synthScheduler struct {
	mu      sync.Mutex
	cond    *sync.Cond
	high    []*synthJob
	low     []*synthJob
	closed  bool
	handler func(*synthJob) synthResult
}

// newSynthScheduler 接收单次推理回调 handler，返回串行调度器，无启动错误。
func newSynthScheduler(handler func(*synthJob) synthResult) *synthScheduler {
	s := &synthScheduler{handler: handler}
	s.cond = sync.NewCond(&s.mu)
	go s.loop()
	return s
}

// submit 提交任务 job 并按上下文 ctx 等待，返回音频字节或取消、调度关闭、推理错误。
func (s *synthScheduler) submit(ctx context.Context, job *synthJob) ([]byte, error) {
	job.ctx = ctx
	job.resultCh = make(chan synthResult, 1)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("语音推理进程正在关闭")
	}
	if job.priority > 0 {
		s.high = append(s.high, job)
	} else {
		s.low = append(s.low, job)
	}
	s.cond.Signal()
	s.mu.Unlock()

	select {
	case res := <-job.resultCh:
		return res.wav, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// close 无参数，唤醒等待线程并拒绝新任务，无返回值，重复关闭无副作用。
func (s *synthScheduler) close() {
	s.mu.Lock()
	s.closed = true
	s.cond.Broadcast()
	s.mu.Unlock()
}

// loop 无参数，串行服务单一模型实例并优先响应当前句，结束时通过结果通道通知排队请求，无返回值。
func (s *synthScheduler) loop() {
	for {
		s.mu.Lock()
		for !s.closed && len(s.high) == 0 && len(s.low) == 0 {
			s.cond.Wait()
		}
		if s.closed {
			// 关闭时通知所有排队请求，避免等待方一直阻塞。
			for _, j := range append(s.high, s.low...) {
				j.resultCh <- synthResult{err: errors.New("语音推理进程已停止")}
			}
			s.high, s.low = nil, nil
			s.mu.Unlock()
			return
		}
		var job *synthJob
		if len(s.high) > 0 {
			job = s.high[0]
			s.high = s.high[1:]
		} else {
			job = s.low[0]
			s.low = s.low[1:]
		}
		s.mu.Unlock()

		// 用户跳句后丢弃已取消的请求，避免浪费推理时间。
		if job.ctx.Err() != nil {
			job.resultCh <- synthResult{err: job.ctx.Err()}
			continue
		}
		job.resultCh <- s.handler(job)
	}
}

// RunWorker 根据上下文 ctx 和命令行字符串数组 args 启动独立推理进程，返回参数、载入、认证或监听错误。
func RunWorker(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("local-tts-worker", flag.ContinueOnError)
	libPath := fs.String("lib", "", "path to libneutts shared library")
	dataDir := fs.String("data-dir", "", "path to neutts-data directory")
	modelDir := fs.String("model-dir", "", "path to model directory containing GGUF weights")
	voicesDir := fs.String("voices-dir", "", "path to voices directory containing voices.json and *.mtv")
	parentPID := fs.Int("parent-pid", 0, "exit when parent process exits")
	threads := fs.Int("threads", 0, "CPU thread count (0 = auto)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *libPath == "" || *dataDir == "" || *modelDir == "" || *voicesDir == "" {
		return errors.New("missing required worker paths (--lib, --data-dir, --model-dir, --voices-dir)")
	}

	// 通过标准输入接收短期凭据，避免暴露在进程参数和环境变量中。
	reader := bufio.NewReader(io.LimitReader(os.Stdin, 1024))
	tokLine, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read auth token: %w", err)
	}
	token := strings.TrimSpace(tokLine)
	if token == "" {
		return errors.New("empty worker auth token")
	}
	expectedAuth := []byte("Bearer " + token)

	voices, err := loadVoicesManifest(*voicesDir)
	if err != nil {
		return fmt.Errorf("load voices manifest: %w", err)
	}

	eng, err := OpenNativeEngine(
		*libPath,
		*dataDir,
		filepath.Join(*modelDir, backboneFile),
		filepath.Join(*modelDir, decoderFile),
		*threads,
	)
	if err != nil {
		return err
	}
	defer eng.Close()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if *parentPID > 0 {
		go watchParentPID(runCtx, *parentPID, cancel)
	}

	scheduler := newSynthScheduler(func(job *synthJob) synthResult {
		samples, serr := synthesizeSafe(eng, *voicesDir, voices, job.text, job.voice, job.lang, 0)
		if serr != nil {
			return synthResult{err: serr}
		}
		return synthResult{wav: encodeFloat32ToWAV(samples, SampleRate)}
	})
	defer scheduler.close()

	mux := http.NewServeMux()
	checkAuth := func(w http.ResponseWriter, r *http.Request) bool {
		got := []byte(r.Header.Get("Authorization"))
		if subtle.ConstantTimeCompare(got, expectedAuth) != 1 {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return false
		}
		return true
	}

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"version": eng.Version(),
			"compute": eng.Compute(),
			"pid":     os.Getpid(),
		})
	})

	mux.HandleFunc("/v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		if !checkAuth(w, r) {
			return
		}
		var req workerSpeechReq
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request body"}`, http.StatusBadRequest)
			return
		}
		text := normalizeSpeakText(req.Input)
		if text == "" {
			http.Error(w, `{"error":"empty input text"}`, http.StatusBadRequest)
			return
		}
		voice := strings.TrimSpace(req.Voice)
		if voice == "" {
			voice = DefaultVoice
		}
		if _, ok := voices[voice]; !ok {
			voice = DefaultVoice
			if _, ok2 := voices[voice]; !ok2 {
				for id := range voices {
					voice = id
					break
				}
			}
		}
		lang := strings.TrimSpace(req.Language)
		if lang == "" {
			lang = detectTextLanguage(text)
		}
		prio := 1
		if strings.EqualFold(r.Header.Get("X-TTS-Priority"), "prefetch") {
			prio = 0
		}
		wav, err := scheduler.submit(r.Context(), &synthJob{
			text:     text,
			voice:    voice,
			lang:     lang,
			priority: prio,
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(wav)))
		_, _ = w.Write(wav)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen loopback: %w", err)
	}
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// 完成回环端口绑定后告知父进程实际地址。
	fmt.Fprintf(os.Stdout, "READY %s\n", ln.Addr().String())

	errCh := make(chan error, 1)
	go func() {
		if serr := srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			errCh <- serr
		}
		close(errCh)
	}()

	select {
	case <-runCtx.Done():
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case serr := <-errCh:
		return serr
	}
}

// watchParentPID 接收上下文 ctx、父进程整数 pid 及取消函数 cancel，父进程消失后停止服务，无返回值和错误。
func watchParentPID(ctx context.Context, pid int, cancel context.CancelFunc) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		if os.Getppid() != pid {
			cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// loadVoicesManifest 读取路径字符串 voicesDir 内的音色字典，返回可用音色或文件、解析和标识错误。
func loadVoicesManifest(voicesDir string) (map[string]voiceManifestEntry, error) {
	raw, err := os.ReadFile(filepath.Join(voicesDir, "voices.json"))
	if err != nil {
		return nil, err
	}
	out := map[string]voiceManifestEntry{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	// 音色标识同时用于组装文件名。拒绝空名和目录分隔符，防止损坏的清单影响宿主状态展示。
	if len(out) == 0 {
		return nil, errors.New("音色清单为空")
	}
	for id := range out {
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
			return nil, errors.New("音色清单含无效标识")
		}
	}
	return out, nil
}

// synthesizeSafe 用引擎 eng、音色目录和字典、正文、音色及语言字符串和整数递归深度生成浮点样本。超深、截断无法拆分或引擎失败时返回错误。
func synthesizeSafe(eng *NativeEngine, voicesDir string, voices map[string]voiceManifestEntry, text, voiceID, textLang string, depth int) ([]float32, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("空文本无法合成")
	}
	if depth > 6 {
		return nil, errors.New("文本拆分过深，无法完整合成")
	}
	if shouldPreSplit(text, textLang) {
		if left, right, ok := splitTextMidpoint(text); ok {
			return synthesizeJoined(eng, voicesDir, voices, left, right, voiceID, textLang, depth+1)
		}
	}
	v := voices[voiceID]
	voicePath := filepath.Join(voicesDir, voiceID+".mtv")
	samples, cutShort, err := eng.Synthesize(voiceID, voicePath, v.Transcript, v.Language, text, textLang, 0)
	if err != nil || cutShort {
		// 输入过长或输出达到三十秒时拆为两段，禁止直接返回被截断的音频。
		if left, right, ok := splitTextMidpoint(text); ok {
			return synthesizeJoined(eng, voicesDir, voices, left, right, voiceID, textLang, depth+1)
		}
		if err != nil {
			return nil, err
		}
		return nil, errors.New("单段音频触发 30 秒上限且无法继续拆分")
	}
	return samples, nil
}

// synthesizeJoined 用引擎 eng、音色目录和字典、左右正文及音色语言字符串和整数深度合成两段。返回拼接样本，任一段失败即返回错误。
func synthesizeJoined(eng *NativeEngine, voicesDir string, voices map[string]voiceManifestEntry, left, right, voiceID, textLang string, depth int) ([]float32, error) {
	a, err := synthesizeSafe(eng, voicesDir, voices, left, voiceID, textLang, depth)
	if err != nil {
		return nil, err
	}
	b, err := synthesizeSafe(eng, voicesDir, voices, right, voiceID, textLang, depth)
	if err != nil {
		return nil, err
	}
	out := make([]float32, 0, len(a)+SubChunkPauseSamples+len(b))
	out = append(out, a...)
	out = append(out, make([]float32, SubChunkPauseSamples)...)
	out = append(out, b...)
	return out, nil
}
