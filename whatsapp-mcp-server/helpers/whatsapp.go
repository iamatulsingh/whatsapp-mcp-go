package helpers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Message struct {
	Timestamp time.Time `json:"timestamp"`
	Sender    string    `json:"sender"`
	Content   string    `json:"content"`
	IsFromMe  bool      `json:"is_from_me"`
	ChatJID   string    `json:"chat_jid"`
	ID        string    `json:"id"`
	ChatName  string    `json:"chat_name,omitempty"`
	MediaType string    `json:"media_type,omitempty"`
}

type Chat struct {
	JID             string    `json:"jid"`
	Name            string    `json:"name,omitempty"`
	LastMessageTime time.Time `json:"last_message_time,omitempty"`
	LastMessage     string    `json:"last_message,omitempty"`
	LastSender      string    `json:"last_sender,omitempty"`
	LastIsFromMe    bool      `json:"last_is_from_me,omitempty"`
}

func (c *Chat) IsGroup() bool {
	return strings.HasSuffix(c.JID, "@g.us")
}

type Contact struct {
	PhoneNumber string `json:"phone_number"`
	Name        string `json:"name,omitempty"`
	JID         string `json:"jid"`
}

type MessageContext struct {
	Message Message   `json:"message"`
	Before  []Message `json:"before"`
	After   []Message `json:"after"`
}

type ListMessagesParams struct {
	After, Before     string
	SenderPhoneNumber *string
	ChatJid           *string
	Query             *string
	Limit, Page       int
	IncludeContext    bool
	ContextBefore     int
	ContextAfter      int
}

func SendMessage(recipient, message string) (bool, string) {
	if recipient == "" {
		return false, "Recipient must be provided"
	}

	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return false, "Authentication failed: " + err.Error()
	}

	payload := map[string]string{
		"recipient": recipient,
		"message":   message,
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", apiBaseURL+"/send", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return false, "Request error: " + err.Error()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return false, fmt.Sprintf("HTTP %d - %s", resp.StatusCode, string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return false, "Failed to parse response"
	}

	success, _ := result["success"].(bool)
	msg, _ := result["message"].(string)
	if msg == "" {
		msg = "Unknown response"
	}

	return success, msg
}

func SendFile(recipient, mediaPath string) (bool, string) {
	if recipient == "" {
		return false, "Recipient must be provided"
	}
	if mediaPath == "" {
		return false, "Media path must be provided"
	}
	mediaPath, err := resolveUploadPath(mediaPath)
	if err != nil {
		return false, err.Error()
	}

	return sendMediaFile(recipient, mediaPath, filepath.Base(mediaPath))
}

func SendAudioVoiceMessage(recipient, mediaPath string) (bool, string) {
	if recipient == "" {
		return false, "Recipient must be provided"
	}
	if mediaPath == "" {
		return false, "Media path must be provided"
	}
	mediaPath, err := resolveUploadPath(mediaPath)
	if err != nil {
		return false, err.Error()
	}

	finalPath := mediaPath
	if !strings.HasSuffix(strings.ToLower(mediaPath), ".ogg") {
		converted, err := ConvertToOpusOggTemp(mediaPath)
		if err != nil {
			return false, "Audio conversion failed (ffmpeg required?): " + err.Error()
		}
		finalPath = converted
		defer os.Remove(finalPath)
	}

	// Name it after the original file; the bridge picks the media type from the extension.
	name := strings.TrimSuffix(filepath.Base(mediaPath), filepath.Ext(mediaPath)) + ".ogg"
	return sendMediaFile(recipient, finalPath, name)
}

// resolveUploadPath only allows files inside MEDIA_UPLOAD_DIR to be uploaded.
// Without it, a tool call (e.g. from a prompt-injected model) could send any
// file the MCP server can read, such as SSH keys, to any WhatsApp recipient.
// Symlinks are resolved before the check; the returned path is the real one.
func resolveUploadPath(mediaPath string) (string, error) {
	baseDir := ReadEnv("MEDIA_UPLOAD_DIR", "")
	if baseDir == "" {
		return "", errors.New("sending files is disabled: set MEDIA_UPLOAD_DIR to the directory files may be sent from")
	}
	realBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		return "", fmt.Errorf("invalid MEDIA_UPLOAD_DIR: %w", err)
	}
	if realBase, err = filepath.Abs(realBase); err != nil {
		return "", fmt.Errorf("invalid MEDIA_UPLOAD_DIR: %w", err)
	}
	if !filepath.IsAbs(mediaPath) {
		mediaPath = filepath.Join(realBase, mediaPath)
	}
	realPath, err := filepath.EvalSymlinks(mediaPath)
	if err != nil {
		return "", errors.New("media file not found: " + mediaPath)
	}
	if realPath, err = filepath.Abs(realPath); err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realBase, realPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("media file must be inside MEDIA_UPLOAD_DIR")
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("media path is not a regular file")
	}
	return realPath, nil
}

// sendMediaFile reads a local file and uploads its contents to the bridge in
// the /send request, so the bridge does not need access to this filesystem.
func sendMediaFile(recipient, filePath, filename string) (bool, string) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return false, "Failed to read media file: " + err.Error()
	}
	if len(data) == 0 {
		return false, "Media file is empty: " + filePath
	}

	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return false, "Authentication failed: " + err.Error()
	}

	payload := map[string]any{
		"recipient":      recipient,
		"media_data":     data, // []byte is base64-encoded by encoding/json
		"media_filename": filename,
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", apiBaseURL+"/send", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return false, "Request error: " + err.Error()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return false, fmt.Sprintf("HTTP %d - %s", resp.StatusCode, string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return false, "Failed to parse response"
	}

	success, _ := result["success"].(bool)
	msg, _ := result["message"].(string)
	if msg == "" {
		msg = "Unknown response"
	}

	return success, msg
}

func DownloadMedia(messageID, chatJID string) (string, error) {
	token, err := GetOrRefreshJwtToken()
	if err != nil {
		return "", fmt.Errorf("authentication failed: %w", err)
	}

	payload := map[string]string{
		"message_id": messageID,
		"chat_jid":   chatJID,
	}

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", apiBaseURL+"/download", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("HTTP %d - %s", resp.StatusCode, string(body))
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}

	if success, ok := result["success"].(bool); !ok || !success {
		msg, _ := result["message"].(string)
		if msg == "" {
			msg = "Unknown error"
		}
		return "", errors.New(msg)
	}

	path, ok := result["path"].(string)
	if !ok || path == "" {
		return "", errors.New("no path returned")
	}

	log.Printf("Media downloaded: %s", path)
	return path, nil
}
