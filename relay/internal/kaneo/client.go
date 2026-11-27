package kaneo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const listPageSize = 100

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

type Task struct {
	ID          string
	Title       string
	Status      string
	Priority    string
	Description string
	DueDate     string
}

type listedTask struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Status      string  `json:"status"`
	Priority    string  `json:"priority"`
	Description *string `json:"description"`
	DueDate     *string `json:"dueDate"`
}

type taskPage struct {
	Data struct {
		Columns []struct {
			Tasks []listedTask `json:"tasks"`
		} `json:"columns"`
		ArchivedTasks []listedTask `json:"archivedTasks"`
		PlannedTasks  []listedTask `json:"plannedTasks"`
	} `json:"data"`
	Pagination struct {
		TotalPages int `json:"totalPages"`
	} `json:"pagination"`
}

func (c *Client) ListTasks(projectID string) ([]Task, error) {
	var tasks []Task
	for page := 1; ; page++ {
		var out taskPage
		path := fmt.Sprintf("/task/tasks/%s?page=%d&limit=%d", url.PathEscape(projectID), page, listPageSize)
		if err := c.do("GET", path, nil, &out); err != nil {
			return nil, err
		}
		listed := out.Data.ArchivedTasks
		listed = append(listed, out.Data.PlannedTasks...)
		for _, column := range out.Data.Columns {
			listed = append(listed, column.Tasks...)
		}
		for _, t := range listed {
			tasks = append(tasks, Task{
				ID:          t.ID,
				Title:       t.Title,
				Status:      t.Status,
				Priority:    t.Priority,
				Description: deref(t.Description),
				DueDate:     deref(t.DueDate),
			})
		}
		if page >= out.Pagination.TotalPages {
			return tasks, nil
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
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
