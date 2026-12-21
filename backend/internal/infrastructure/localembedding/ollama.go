package localembedding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	p "ai-eino-interview-agent/internal/domain/project"
)

const Adapter = "ollama-loopback-v1"

// LocalOllama binds an operator-provisioned, isolated Ollama daemon. The
// daemon and its model directory must not be shared with untrusted clients.
// Model listing is an identity check, not a remote attestation of the daemon.
type LocalOllama struct {
	base   string
	spec   p.EmbeddingSpec
	client *http.Client
}

var localTag = regexp.MustCompile("^[a-z0-9][a-z0-9_.-]{0,63}:[a-z0-9][a-z0-9_.-]{0,63}$")
var errContextLength = errors.New("embedding input exceeds context length")

func Open(ctx context.Context, address string, spec p.EmbeddingSpec, timeout time.Duration) (*LocalOllama, error) {
	host, port, addrErr := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	n, numErr := strconv.Atoi(port)
	if ctx == nil || addrErr != nil || ip == nil || !ip.IsLoopback() || numErr != nil || n < 1 || n > 65535 ||
		spec.Validate() != nil || spec.Adapter != Adapter || spec.Fixture || !spec.External ||
		!p.Hash(spec.Revision).Valid() || !localTag.MatchString(spec.Model) ||
		strings.HasSuffix(spec.Model, ":latest") || strings.Contains(spec.Model, "cloud") ||
		spec.MaxBatchBytes > 1<<20 || timeout <= 0 || timeout > 30*time.Second {
		return nil, p.ErrProductionIndexDisabled
	}
	base := "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(n))
	c := &LocalOllama{
		base: base,
		spec: spec,
		client: &http.Client{
			Timeout:       timeout,
			Transport:     &http.Transport{DisableKeepAlives: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if _, err := c.vectors(ctx, []string{"local embedding readiness check"}); err != nil {
		return nil, errors.Join(p.ErrProductionIndexDisabled, err)
	}
	return c, nil
}

func (c *LocalOllama) Spec() p.EmbeddingSpec {
	if c == nil {
		return p.EmbeddingSpec{}
	}
	return c.spec
}

func (c *LocalOllama) request(ctx context.Context, method, path string, body, dst any, max int64) error {
	var src io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return p.ErrInvalid
		}
		src = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, src)
	if err != nil {
		return p.ErrInvalid
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return p.ErrIndexTemporary
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == http.StatusBadRequest && inputContextLengthError(res.Body) {
			return errContextLength
		}
		return p.ErrIndexTemporary
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return p.ErrIndexTemporary
	}
	if int64(len(raw)) > max || json.Unmarshal(raw, dst) != nil {
		return p.ErrIndexIntegrity
	}
	return nil
}

func inputContextLengthError(body io.Reader) bool {
	raw, err := io.ReadAll(io.LimitReader(body, 4096))
	if err != nil {
		return false
	}
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return false
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(payload.Error)), "input length exceeds the context length")
}

func (c *LocalOllama) checkModel(ctx context.Context) error {
	var listed struct {
		Models []struct {
			Model       string
			Digest      string
			RemoteHost  string `json:"remote_host"`
			RemoteModel string `json:"remote_model"`
			Size        int64
			Details     struct{ Format string }
		}
	}
	if err := c.request(ctx, http.MethodGet, "/api/tags", nil, &listed, 1<<20); err != nil {
		return err
	}
	matches := 0
	for _, m := range listed.Models {
		if m.Model != c.spec.Model {
			continue
		}
		if m.Digest != c.spec.Revision || m.Details.Format != "gguf" || m.Size <= 0 || m.RemoteHost != "" || m.RemoteModel != "" {
			return p.ErrIndexIntegrity
		}
		matches++
	}
	if matches != 1 {
		return p.ErrIndexIntegrity
	}
	return nil
}

func (c *LocalOllama) vectors(ctx context.Context, texts []string) ([][]float32, error) {
	if ctx == nil || c == nil || c.client == nil {
		return nil, p.ErrProductionIndexDisabled
	}
	if len(texts) < 1 || len(texts) > c.spec.MaxBatchItems {
		return nil, p.ErrDerivedLimit
	}
	batch := 0
	for _, s := range texts {
		if s == "" || !utf8.ValidString(s) {
			return nil, p.ErrInvalid
		}
		batch += len(s)
		if len(s) > c.spec.MaxInputBytes || batch > c.spec.MaxBatchBytes {
			return nil, p.ErrDerivedLimit
		}
	}
	ctx, cancel := context.WithTimeout(ctx, c.client.Timeout)
	defer cancel()
	if err := c.checkModel(ctx); err != nil {
		return nil, err
	}
	var got struct {
		Model      string
		Embeddings [][]float32
	}
	request := map[string]any{"model": c.spec.Model, "input": texts, "truncate": false, "keep_alive": "30s"}
	if err := c.request(ctx, http.MethodPost, "/api/embed", request, &got, int64(len(texts)*c.spec.Dimension*64+4096)); err != nil {
		return nil, err
	}
	if got.Model != c.spec.Model || len(got.Embeddings) != len(texts) {
		return nil, p.ErrIndexIntegrity
	}
	for _, v := range got.Embeddings {
		if !p.ValidVector(v, c.spec.Dimension) {
			return nil, p.ErrIndexIntegrity
		}
	}
	if err := c.checkModel(ctx); err != nil {
		return nil, err
	}
	return got.Embeddings, nil
}

func (c *LocalOllama) Embed(ctx context.Context, input []p.EmbeddingInput) ([]p.EmbeddingOutput, error) {
	texts := make([]string, len(input))
	seen := make(map[string]struct{}, len(input))
	for i, item := range input {
		if _, duplicate := seen[item.ChunkID]; duplicate || item.ChunkID == "" || p.HashBytes([]byte(item.Text)) != item.InputHash {
			return nil, p.ErrIndexIntegrity
		}
		seen[item.ChunkID] = struct{}{}
		texts[i] = item.Text
	}
	rows, err := c.vectors(ctx, texts)
	if errors.Is(err, errContextLength) {
		rows, err = c.segmentVectors(ctx, texts)
	}
	if err != nil {
		if errors.Is(err, errContextLength) {
			return nil, p.ErrDerivedLimit
		}
		return nil, err
	}
	if len(rows) != len(input) {
		return nil, p.ErrIndexIntegrity
	}
	out := make([]p.EmbeddingOutput, len(input))
	for i, item := range input {
		out[i] = p.EmbeddingOutput{ChunkID: item.ChunkID, InputHash: item.InputHash, Vector: rows[i]}
	}
	return out, nil
}

// segmentVectors runs only after Ollama explicitly rejects a batch because an
// input exceeds the model context. Ollama measures each input independently,
// so isolate each failing input, split it only at valid UTF-8 boundaries, and
// combine every leaf vector back into one vector per chunk. Truncation stays
// disabled and every source byte remains represented.
func (c *LocalOllama) segmentVectors(ctx context.Context, texts []string) ([][]float32, error) {
	rows := make([][]float32, len(texts))
	for i, text := range texts {
		row, err := c.segmentText(ctx, text)
		if err != nil {
			return nil, err
		}
		rows[i] = row
	}
	return rows, nil
}

func (c *LocalOllama) segmentText(ctx context.Context, text string) ([]float32, error) {
	rows, err := c.vectors(ctx, []string{text})
	if err == nil {
		if len(rows) != 1 {
			return nil, p.ErrIndexIntegrity
		}
		return rows[0], nil
	}
	if !errors.Is(err, errContextLength) {
		return nil, err
	}
	left, right, ok := splitEmbeddingText(text)
	if !ok {
		return nil, p.ErrDerivedLimit
	}
	leftVector, err := c.segmentText(ctx, left)
	if err != nil {
		return nil, err
	}
	rightVector, err := c.segmentText(ctx, right)
	if err != nil {
		return nil, err
	}
	return combineEmbeddingVectors(left, right, leftVector, rightVector, c.spec.Dimension)
}

func splitEmbeddingText(text string) (string, string, bool) {
	n := len(text)
	if n < 2 {
		return "", "", false
	}
	mid := n / 2
	low := n / 4
	if low < 1 {
		low = 1
	}
	high := n - low
	if high >= n {
		high = n - 1
	}
	cut := 0
	for i := mid; i >= low; i-- {
		if text[i] == '\n' && i+1 < n {
			cut = i + 1
			break
		}
	}
	if cut == 0 {
		for i := mid; i <= high; i++ {
			if text[i] == '\n' && i+1 < n {
				cut = i + 1
				break
			}
		}
	}
	if cut == 0 {
		cut = mid
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		if cut == 0 {
			cut = mid
			for cut < n && !utf8.RuneStart(text[cut]) {
				cut++
			}
		}
	}
	if cut <= 0 || cut >= n || !utf8.ValidString(text[:cut]) || !utf8.ValidString(text[cut:]) {
		return "", "", false
	}
	return text[:cut], text[cut:], true
}

func combineEmbeddingVectors(left, right string, leftVector, rightVector []float32, dimension int) ([]float32, error) {
	if len(left) == 0 || len(right) == 0 || !p.ValidVector(leftVector, dimension) || !p.ValidVector(rightVector, dimension) {
		return nil, p.ErrIndexIntegrity
	}
	total := float64(len(left) + len(right))
	out := make([]float32, dimension)
	for i := 0; i < dimension; i++ {
		out[i] = float32((float64(leftVector[i])*float64(len(left)) + float64(rightVector[i])*float64(len(right))) / total)
	}
	if !p.ValidVector(out, dimension) {
		return nil, p.ErrIndexIntegrity
	}
	return out, nil
}

func (c *LocalOllama) EmbedTexts(ctx context.Context, texts []string) ([][]float64, error) {
	rows, err := c.vectors(ctx, texts)
	if errors.Is(err, errContextLength) {
		return nil, p.ErrIndexTemporary
	}
	if err != nil {
		return nil, err
	}
	out := make([][]float64, len(rows))
	for i, row := range rows {
		out[i] = make([]float64, len(row))
		for j, v := range row {
			out[i][j] = float64(v)
		}
	}
	return out, nil
}
