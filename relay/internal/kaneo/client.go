package kaneo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

func New(baseURL, apiKey string) *Client {
	return &Client{baseURL: baseURL, apiKey: apiKey, http: &http.Client{}}
}

type NewTask struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Priority    string `json:"priority"`
	Status      string `json:"status"`
}

func (c *Client) CreateTask(projectID string, t NewTask) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := c.do("POST", "/task/"+url.PathEscape(projectID), t, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

func (c *Client) UpdateStatus(id, status string) error {
	return c.update(id, "status", "status", status)
}

func (c *Client) UpdatePriority(id, priority string) error {
	return c.update(id, "priority", "priority", priority)
}

func (c *Client) UpdateTitle(id, title string) error {
	return c.update(id, "title", "title", title)
}

func (c *Client) UpdateDescription(id, description string) error {
	return c.update(id, "description", "description", description)
}

func (c *Client) UpdateDueDate(id, dueDate string) error {
	body := map[string]string{}
	if dueDate != "" {
		body["dueDate"] = dueDate
	}
	return c.do("PUT", "/task/due-date/"+url.PathEscape(id), body, nil)
}

func (c *Client) DeleteTask(id string) error {
	return c.do("DELETE", "/task/"+url.PathEscape(id), nil, nil)
}

func (c *Client) CreateComment(taskID, content string) error {
	return c.do("POST", "/comment/"+url.PathEscape(taskID), map[string]string{"content": content}, nil)
}

func (c *Client) update(id, route, field, value string) error {
	return c.do("PUT", "/task/"+route+"/"+url.PathEscape(id), map[string]string{field: value}, nil)
}

func (c *Client) do(method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("kaneo %s %s: %d %s", method, path, resp.StatusCode, msg)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
