package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"cloud-client/internal/config"
	"cloud-client/pkg/logger"
)

var (
	ErrUnableToContactCloud = errors.New("Não foi possível conectar aos servidores da Cloud.")
	ErrInvalidToken         = errors.New("Token inválido ou não encontrado.")
	ErrConnectionExpired    = errors.New("Este token de conexão expirou.")
)

type CloudClient interface {
	Connect(ctx context.Context, token string) (*ConnectResponse, error)
	Confirm(ctx context.Context, connectionID, accessToken string) (*ConfirmResponse, error)
	GetNetworkEndpoints(ctx context.Context, token string) (*EndpointsResponse, error)
}

type Client struct {
	baseURL    string
	httpClient *http.Client
	userAgent  string
	logger     *logger.Logger
}

func NewClient(cfg *config.Config, log *logger.Logger) *Client {
	return &Client{
		baseURL: cfg.BaseURL,
		httpClient: &http.Client{
			Timeout: cfg.Timeout,
		},
		userAgent: cfg.UserAgent,
		logger:    log,
	}
}

func NewClientWithHTTP(baseURL string, httpClient *http.Client, userAgent string, log *logger.Logger) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		baseURL:    baseURL,
		httpClient: httpClient,
		userAgent:  userAgent,
		logger:     log,
	}
}

func (c *Client) Connect(ctx context.Context, token string) (*ConnectResponse, error) {
	reqBody := ConnectRequest{Token: token}
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal connect request: %w", err)
	}

	url := c.baseURL + "/client/connect"
	if c.logger != nil {
		c.logger.Debug("HTTP POST %s", url)
		c.logger.Debug("Request Body: %s", string(bodyBytes))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnableToContactCloud, err)
	}

	req.Header.Set("Content-Type", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if c.logger != nil {
			c.logger.Debug("HTTP request error: %v", err)
		}
		return nil, fmt.Errorf("%w: %v", ErrUnableToContactCloud, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if c.logger != nil {
		c.logger.Debug("HTTP Status: %d", resp.StatusCode)
		c.logger.Debug("Response Body: %s", string(respBody))
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, ErrInvalidToken
	}

	if resp.StatusCode == http.StatusGone {
		return nil, ErrConnectionExpired
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp ErrorResponse
		_ = json.Unmarshal(respBody, &errResp)
		msg := errResp.Message
		if msg == "" {
			msg = errResp.Error
		}
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "invalid token") || strings.Contains(lower, "token invalid") || strings.Contains(lower, "token inválido") || strings.Contains(lower, "token not found") || strings.Contains(lower, "token não encontrado") {
			return nil, ErrInvalidToken
		}
		if strings.Contains(lower, "expired") || strings.Contains(lower, "expirou") {
			return nil, ErrConnectionExpired
		}
		if msg != "" {
			return nil, fmt.Errorf("%w: %s", ErrUnableToContactCloud, msg)
		}
		return nil, fmt.Errorf("%w: %s returned HTTP status %d", ErrUnableToContactCloud, url, resp.StatusCode)
	}

	var rawResp ConnectApiResponse
	if err := json.Unmarshal(respBody, &rawResp); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON response: %v", ErrUnableToContactCloud, err)
	}

	connectResp := rawResp.ConnectResponse
	if rawResp.Connection != nil {
		connectResp = *rawResp.Connection
	}

	return &connectResp, nil
}

func (c *Client) Confirm(ctx context.Context, connectionID, accessToken string) (*ConfirmResponse, error) {
	reqBody := ConfirmRequest{
		ConnectionID: connectionID,
		AccessToken:  strings.TrimSpace(accessToken),
	}
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal confirm request: %w", err)
	}

	url := c.baseURL + "/client/confirm"
	if c.logger != nil {
		c.logger.Debug("HTTP POST %s", url)
		c.logger.Debug("Request Body: %s", string(bodyBytes))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnableToContactCloud, err)
	}

	req.Header.Set("Content-Type", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if c.logger != nil {
			c.logger.Debug("HTTP request error: %v", err)
		}
		return nil, fmt.Errorf("%w: %v", ErrUnableToContactCloud, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if c.logger != nil {
		c.logger.Debug("HTTP Status: %d", resp.StatusCode)
		c.logger.Debug("Response Body: %s", string(respBody))
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, ErrInvalidToken
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp ErrorResponse
		_ = json.Unmarshal(respBody, &errResp)
		if errResp.Message != "" {
			return nil, fmt.Errorf("%w: %s", ErrUnableToContactCloud, errResp.Message)
		}
		return nil, fmt.Errorf("%w: %s returned HTTP status %d", ErrUnableToContactCloud, url, resp.StatusCode)
	}

	var confirmResp ConfirmResponse
	if err := json.Unmarshal(respBody, &confirmResp); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON response: %v", ErrUnableToContactCloud, err)
	}

	return &confirmResp, nil
}

func (c *Client) GetNetworkEndpoints(ctx context.Context, token string) (*EndpointsResponse, error) {
	url := c.baseURL + "/network/endpoints"
	if c.logger != nil {
		c.logger.Debug("HTTP GET %s", url)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnableToContactCloud, err)
	}

	trimmedToken := strings.TrimSpace(token)
	if trimmedToken != "" {
		req.Header.Set("X-Access-Token", trimmedToken)
		req.Header.Set("Authorization", "Bearer "+trimmedToken)
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if c.logger != nil {
			c.logger.Debug("HTTP request error: %v", err)
		}
		return nil, fmt.Errorf("%w: %v", ErrUnableToContactCloud, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if c.logger != nil {
		c.logger.Debug("HTTP Status: %d", resp.StatusCode)
		c.logger.Debug("Response Body: %s", string(respBody))
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, ErrInvalidToken
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp ErrorResponse
		_ = json.Unmarshal(respBody, &errResp)
		if errResp.Message != "" {
			return nil, fmt.Errorf("%w: %s", ErrUnableToContactCloud, errResp.Message)
		}
		if errResp.Error != "" {
			return nil, fmt.Errorf("%w: %s", ErrUnableToContactCloud, errResp.Error)
		}
		return nil, fmt.Errorf("%w: %s returned HTTP status %d", ErrUnableToContactCloud, url, resp.StatusCode)
	}

	var endpointsResp EndpointsResponse
	if err := json.Unmarshal(respBody, &endpointsResp); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON response: %v", ErrUnableToContactCloud, err)
	}

	return &endpointsResp, nil
}

