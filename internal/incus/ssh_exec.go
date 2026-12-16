package incus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// HostSSHExecutor is implemented by connectors that maintain an SSH transport to the host OS.
type HostSSHExecutor interface {
	ExecHostSSH(ctx context.Context, command string) (stdout string, stderr string, err error)
}

// ProfileManager is an optional interface for creating and deleting Incus profiles (GP02).
type ProfileManager interface {
	CreateProfile(ctx context.Context, project, name, description string, config map[string]string, devices map[string]map[string]string) error
	DeleteProfile(ctx context.Context, project, name string) error
}

// CreateProfile creates an Incus profile with optional config and hardware devices (GP02).
func (c *HTTPConnector) CreateProfile(ctx context.Context, project, name, description string, config map[string]string, devices map[string]map[string]string) error {
	if project == "" {
		project = "default"
	}
	if config == nil {
		config = map[string]string{}
	}
	if devices == nil {
		devices = map[string]map[string]string{}
	}
	body := map[string]any{
		"name":        name,
		"description": description,
		"config":      config,
		"devices":     devices,
	}
	p := "/1.0/profiles?project=" + url.QueryEscape(project)
	_, _, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return err
}

// DeleteProfile deletes an unused Incus profile (GP02).
func (c *HTTPConnector) DeleteProfile(ctx context.Context, project, name string) error {
	if project == "" {
		project = "default"
	}
	p := "/1.0/profiles/" + url.PathEscape(name) + "?project=" + url.QueryEscape(project)
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

// ExecHostSSH executes a shell command on the managed host over the connector's pinned SSH connection.
func (c *HTTPConnector) ExecHostSSH(ctx context.Context, command string) (string, string, error) {
	if c.host.TransportType != TransportSSHUnix {
		return "", "", errors.New("host OS management requires an SSH transport (ssh_unix)")
	}
	client, err := c.ensureSSH(ctx, false, nil)
	if err != nil {
		return "", "", err
	}
	sess, err := client.NewSession()
	if err != nil {
		return "", "", fmt.Errorf("open SSH session: %w", err)
	}
	defer sess.Close()

	var stdoutBuf, stderrBuf bytes.Buffer
	sess.Stdout = &stdoutBuf
	sess.Stderr = &stderrBuf

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(command)
	}()

	select {
	case <-ctx.Done():
		_ = sess.Close()
		return stdoutBuf.String(), stderrBuf.String(), ctx.Err()
	case runErr := <-done:
		return stdoutBuf.String(), stderrBuf.String(), runErr
	}
}
