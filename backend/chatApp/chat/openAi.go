package chat

import (
	"ai-eino-interview-agent/internal/errors"
	usermodel "ai-eino-interview-agent/internal/model"
	"ai-eino-interview-agent/internal/perfdiag"
	"ai-eino-interview-agent/internal/service/common"
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
)

func CreatOpenAiChatModel(ctx context.Context, userId uint) (model.ToolCallingChatModel, error) {
	result, err := usermodel.UserModelDao.GetDefaultUserModel(int64(userId))
	if err != nil {

		return nil, errors.NewDBError("Failed to get user model", err)
	}
	apiKey, err := common.DecryptAPIKey(result.APIKeyEncrypted)
	if err != nil {
		return nil, errors.NewInternalError("Failed to decrypt API key", err)
	}
	key := apiKey

	// Validate API Key format (basic check)
	key = strings.TrimSpace(key)
	if len(key) < 10 || key == "123456" {
		return nil, errors.NewInvalidParamError("Invalid API Key detected (too short or default value). Please update your API Key in settings.")
	}

	//模型名称
	modelName := strings.TrimSpace(result.ModelKey)
	//api url
	rawURL := result.BaseURL
	// Filter out non-printable and non-ASCII characters to prevent "invisible char" issues
	url := strings.Map(func(r rune) rune {
		if r > 126 || r < 33 { // Keep only printable ASCII (33-126)
			return -1
		}
		return r
	}, rawURL)

	// Remove /chat/completions if present (to avoid duplication when SDK adds it)
	url = strings.TrimSuffix(url, "/chat/completions")
	url = strings.TrimSuffix(url, "/") // Trim again in case it was .../chat/completions/

	// Log the configuration (masking key)
	// fmt.Printf("Creating OpenAI Chat Model: BaseURL=%s, Model=%s, Key=...%s\n", url, modelName, key[len(key)-4:])

	// Check if using Volcengine but model ID doesn't look like an endpoint ID
	if strings.Contains(url, "volces.com") && !strings.HasPrefix(modelName, "ep-") {
		// Just a warning log, or maybe we can hint the user in error message later
		// fmt.Printf("Warning: Volcengine usually requires Endpoint ID (starting with ep-) as Model, but got: %s\n", modelName)
	}

	// Create a custom HTTP client with logging and robust settings
	httpClient := &http.Client{
		Timeout: 0, // No timeout, use context deadline
		Transport: &loggingTransport{
			Transport: &http.Transport{
				DisableKeepAlives:     true,             // Disable KeepAlives to avoid EOF on idle connections
				TLSHandshakeTimeout:   10 * time.Second, // Timeout for TLS handshake
				ResponseHeaderTimeout: perfdiag.ResponseHeaderTimeout,
				ForceAttemptHTTP2:     false, // Force HTTP/1.1 to avoid HTTP/2 framing errors
			},
		},
	}

	chatModel, err := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		APIKey:     key,
		Model:      modelName,
		BaseURL:    url,
		HTTPClient: httpClient,
	})
	if err != nil {
		// Check for specific error types and wrap them appropriately
		errMsg := strings.ToLower(err.Error())
		switch {
		case strings.Contains(errMsg, "insufficient_quota") ||
			strings.Contains(errMsg, "billing_not_active") ||
			strings.Contains(errMsg, "quota_exceeded") ||
			strings.Contains(errMsg, "insufficient tokens"):
			return nil, errors.NewInsufficientTokensError("Model API: Insufficient tokens or quota exceeded. Please check your account balance.", err)

		case strings.Contains(errMsg, "rate_limit_exceeded") ||
			strings.Contains(errMsg, "too_many_requests") ||
			strings.Contains(errMsg, "rate limit"):
			return nil, errors.NewRateLimitExceededError("Model API: Rate limit exceeded. Please try again later.", err)

		case strings.Contains(errMsg, "context_length_exceeded") ||
			strings.Contains(errMsg, "maximum context length") ||
			strings.Contains(errMsg, "token limit"):
			return nil, errors.NewContextLengthExceededError("Model API: Context length exceeded. Please try with shorter input.", err)

		default:
			return nil, errors.NewOpenAIError("Failed to create OpenAI chat model", err)
		}
	}

	return chatModel, nil
}

// loggingTransport emits content-free call timing. It deliberately does not
// inspect or log request/response bodies, URLs, headers, prompts or secrets.
type loggingTransport struct {
	Transport http.RoundTripper
}

func (t *loggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	started := time.Now()
	resp, err := t.Transport.RoundTrip(req)
	statusCode := 0
	if resp != nil {
		statusCode = resp.StatusCode
	}
	perfdiag.RecordModelCall(req.Context(), started, statusCode, err)
	return resp, err
}
