// Package subsonic provides a client for the Subsonic API.
package subsonic

import (
	"cmp"
	"context"
	"crypto/md5" //nolint:gosec // Subsonic token authentication requires MD5
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// AuthMode selects how the client authenticates to Subsonic.
type AuthMode string

const (
	AuthToken    AuthMode = "token"
	AuthPassword AuthMode = "password"
)

const (
	apiVersion = "1.16.1"
	clientName = "wrtag"
)

// Client calls the Subsonic API.
type Client struct {
	BaseURL    string
	User       string
	Password   string
	Auth       AuthMode
	HTTPClient *http.Client
}

// StartScan asks Subsonic to scan its library for new media.
func (c *Client) StartScan(ctx context.Context) error {
	if c.BaseURL == "" {
		return errors.New("no subsonic url provided")
	}
	if c.User == "" {
		return errors.New("no subsonic user provided")
	}
	if c.Password == "" {
		return errors.New("no subsonic password provided")
	}

	auth := cmp.Or(c.Auth, AuthToken)
	switch auth {
	case AuthToken, AuthPassword:
	default:
		return fmt.Errorf("unknown subsonic auth mode %q", auth)
	}

	params := url.Values{}
	params.Set("u", c.User)
	params.Set("v", apiVersion)
	params.Set("c", clientName)
	params.Set("f", "json")

	switch auth {
	case AuthToken:
		password, err := decodePassword(c.Password)
		if err != nil {
			return fmt.Errorf("decode password: %w", err)
		}
		salt, err := newSalt()
		if err != nil {
			return fmt.Errorf("generate salt: %w", err)
		}
		sum := md5.Sum([]byte(password + salt)) //nolint:gosec // Subsonic token authentication requires MD5
		params.Set("s", salt)
		params.Set("t", hex.EncodeToString(sum[:]))
	case AuthPassword:
		if err := validatePassword(c.Password); err != nil {
			return fmt.Errorf("invalid password: %w", err)
		}
		params.Set("p", c.Password)
	}

	endpoint, err := url.JoinPath(c.BaseURL, "rest", "startScan.view")
	if err != nil {
		return fmt.Errorf("build endpoint: %w", err)
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("parse endpoint: %w", err)
	}
	// preserve any query already present in the base url
	query := u.Query()
	for k, vs := range params {
		for _, v := range vs {
			query.Set(k, v)
		}
	}
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request start scan: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("subsonic returned non 2xx: %d", resp.StatusCode)
	}

	var body struct {
		Response struct {
			Status string `json:"status"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"subsonic-response"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if body.Response.Status != "ok" {
		if body.Response.Error != nil {
			return fmt.Errorf("subsonic error %d: %s", body.Response.Error.Code, body.Response.Error.Message)
		}
		return fmt.Errorf("subsonic returned status %q", body.Response.Status)
	}

	return nil
}

func newSalt() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func decodePassword(password string) (string, error) {
	encoded, ok := strings.CutPrefix(password, "enc:")
	if !ok {
		return password, nil
	}
	b, err := hex.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("decode hex: %w", err)
	}
	return string(b), nil
}

func validatePassword(password string) error {
	if encoded, ok := strings.CutPrefix(password, "enc:"); ok {
		if _, err := hex.DecodeString(encoded); err != nil {
			return fmt.Errorf("decode hex: %w", err)
		}
	}
	return nil
}
