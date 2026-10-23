package provider

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ImageTask describes an OpenAI images API whose answer may start a task.
// Paths are dotted JSON field names; ResultPath selects an array of image
// objects, or a single image URL. Empty paths use OpenAI's data array.
type ImageTask struct {
	StartField string `json:"startField,omitempty"`
	IDPath     string `json:"idPath,omitempty"`
	StatusURL  string `json:"statusURL,omitempty"`
	ResultURL  string `json:"resultURL,omitempty"`
	StatusPath string `json:"statusPath,omitempty"`
	ResultPath string `json:"resultPath,omitempty"`
	ImagePath  string `json:"imagePath,omitempty"`
	Interval   int    `json:"interval,omitempty"`
}

func (t *ImageTask) Check(p Provider) error {
	if t == nil {
		return nil
	}
	if p.Account != nil || p.Chat == "" {
		return errors.New("image tasks need a custom provider with an OpenAI-compatible URL")
	}
	if t.IDPath == "" && t.StatusURL == "" && t.ResultURL == "" {
		return errors.New("image task needs an ID path or a query URL field")
	}
	if t.StatusURL != "" && t.ResultURL != "" && t.StatusPath == "" {
		return errors.New("image task with separate status and result URLs needs a status path")
	}
	if t.IDPath == "" && (strings.Contains(t.StatusURL, "{id}") || strings.Contains(t.ResultURL, "{id}")) {
		return errors.New("image task URL with {id} needs an ID path")
	}
	if t.StatusURL == "" && t.ResultURL == "" {
		return errors.New("image task needs a status or result URL")
	}
	if t.ImagePath != "" && t.ResultPath == "" {
		return errors.New("image task image path needs a result path")
	}
	if t.StartField == "model" || t.StartField == "prompt" || t.StartField == "n" || t.StartField == "size" || t.StartField == "quality" || t.StartField == "background" || t.StartField == "output_format" || t.StartField == "response_format" {
		return errors.New("image task start field cannot replace an image request field")
	}
	if t.Interval < 0 || t.Interval > 60 {
		return errors.New("image task interval must be 0–60 seconds")
	}
	for _, path := range []string{t.IDPath, t.StatusPath, t.ResultPath, t.ImagePath, t.StartField} {
		if strings.ContainsAny(path, " /[]{}") {
			return fmt.Errorf("image task field %q must be dotted JSON names", path)
		}
	}
	for _, endpoint := range []string{t.StatusURL, t.ResultURL} {
		if endpoint == "" || strings.HasPrefix(endpoint, "$.") {
			continue
		}
		u, err := url.Parse(endpoint)
		if err != nil || u.User != nil || u.Fragment != "" || u.IsAbs() && u.Scheme != "https" && u.Scheme != "http" || u.Host != "" && !u.IsAbs() || strings.HasPrefix(endpoint, "//") {
			return fmt.Errorf("image task URL %q is invalid", endpoint)
		}
		if u.IsAbs() {
			base, err := url.Parse(p.Chat)
			if err != nil || !strings.EqualFold(u.Host, base.Host) || u.Scheme != base.Scheme {
				return errors.New("image task URL must use the provider's origin")
			}
		}
	}
	return nil
}
