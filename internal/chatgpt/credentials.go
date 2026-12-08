package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

type credentials struct {
	TelegramOwner int64     `json:"telegram_owner"`
	ClientID      string    `json:"client_id"`
	Subject       string    `json:"subject"`
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token"`
	IDToken       string    `json:"id_token,omitempty"`
	Scope         []string  `json:"scopes"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// The stable sidecar lock protects rotating refresh tokens across app processes.
// Locking the credentials file itself would lose mutual exclusion after rename.
func (c *Client) accessToken(ctx context.Context) (string, error) {
	lock, err := os.OpenFile(c.path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", fmt.Errorf("open ChatGPT session lock: %w", err)
	}
	defer lock.Close()
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return "", fmt.Errorf("lock ChatGPT session: %w", err)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	f, err := os.Open(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrReconnect
	}
	if err != nil {
		return "", fmt.Errorf("open ChatGPT session: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("ChatGPT credentials require a private regular file (0600)")
	}
	var cred credentials
	if err := json.NewDecoder(io.LimitReader(f, 128<<10)).Decode(&cred); err != nil {
		return "", errors.New("invalid ChatGPT credentials file")
	}
	if c.ownerID <= 0 || cred.TelegramOwner != c.ownerID {
		return "", ErrReconnect
	}
	if cred.ClientID == "" || cred.ClientID == "dynamic_agent_client" || cred.Subject == "" || cred.RefreshToken == "" || cred.AccessToken == "" || !canInvoke(cred.Scope) {
		return "", ErrReconnect
	}
	if time.Until(cred.ExpiresAt) > time.Minute {
		return cred.AccessToken, nil
	}
	if err := c.refresh(ctx, &cred); err != nil {
		if errors.Is(err, ErrReconnect) {
			// Keep the issued client ID and verified subject for the next sign-in.
			if saveErr := saveCredentials(c.path, credentials{TelegramOwner: cred.TelegramOwner, ClientID: cred.ClientID, Subject: cred.Subject}); saveErr != nil {
				return "", fmt.Errorf("clear expired ChatGPT session: %w", saveErr)
			}
		}
		return "", err
	}
	if err := saveCredentials(c.path, cred); err != nil {
		return "", fmt.Errorf("save rotated ChatGPT credentials: %w", err)
	}
	if !canInvoke(cred.Scope) {
		return "", ErrReconnect
	}
	return cred.AccessToken, nil
}

func canInvoke(scope []string) bool {
	return slices.Contains(scope, "resource.invoke") && slices.Contains(scope, "chatgpt.tokens.use.direct")
}

func (c *Client) refresh(ctx context.Context, cred *credentials) error {
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {cred.ClientID}, "refresh_token": {cred.RefreshToken}, "resource": {apiURL}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("refresh ChatGPT access: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
			switch responseCode(resp.Body) {
			case "invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused":
				return ErrReconnect
			}
		}
		return fmt.Errorf("ChatGPT refresh returned HTTP %d", resp.StatusCode)
	}
	var tok struct {
		Access  string  `json:"access_token"`
		Refresh string  `json:"refresh_token"`
		Type    string  `json:"token_type"`
		Scope   *string `json:"scope"`
		Expires int     `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&tok); err != nil {
		return errors.New("invalid ChatGPT refresh response")
	}
	if !strings.EqualFold(tok.Type, "Bearer") || tok.Access == "" || tok.Refresh == "" || tok.Expires <= 0 {
		return errors.New("incomplete ChatGPT refresh response")
	}
	cred.AccessToken = tok.Access
	cred.RefreshToken = tok.Refresh
	cred.ExpiresAt = time.Now().UTC().Add(time.Duration(tok.Expires) * time.Second)
	if tok.Scope != nil {
		cred.Scope = strings.Fields(*tok.Scope)
	}
	return nil
}

func saveCredentials(path string, cred credentials) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".chatgpt-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := json.NewEncoder(file).Encode(cred); err != nil { //nolint:gosec // Private 0600 session file for the rotating token.
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
