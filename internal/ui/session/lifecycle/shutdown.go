package lifecycle

import (
	"errors"
	"fmt"
	"strings"
)

func stopWorkspace(services Services, request Request) (result Result, err error) {
	retry := request.Target.Sessions
	result.Failed = retry
	release, err := services.Driver.LockWorkspace(true)
	if err != nil {
		return result, err
	}
	defer func() {
		if result.ReleaseWorkspace == nil {
			release()
		}
	}()

	live, err := services.Driver.ManagedSessionIDs()
	if err != nil {
		return result, fmt.Errorf("listing live local sessions for shutdown: %w", err)
	}
	if len(live) != 0 {
		host, err := services.Driver.WorkspaceHost()
		if err != nil {
			return result, fmt.Errorf("checking the terminal hosting Agent Manager: %w", err)
		}
		if host != "" {
			return result, errors.New("this manager is running inside a managed session; open it in a separate terminal to stop all sessions")
		}
	}
	if len(live) != 0 || len(retry) != 0 {
		sessions, err := services.Store.ListSessions(true)
		if err != nil {
			return result, fmt.Errorf("listing saved local sessions for shutdown: %w", err)
		}
		socket := services.Driver.SocketPath()
		owned := make(map[string]bool, len(sessions))
		for _, sess := range sessions {
			if sess.TmuxSocket == "" || sess.TmuxSocket == socket {
				owned[sess.ID] = true
			}
		}
		targeted := make(map[string]bool, len(live)+len(retry))
		var unmatched []string
		for _, id := range live {
			if !owned[id] {
				unmatched = append(unmatched, id)
			}
			targeted[id] = true
		}
		if len(unmatched) != 0 {
			return result, fmt.Errorf("managed sessions are outside this profile: %s", strings.Join(unmatched, ", "))
		}
		for _, sess := range retry {
			targeted[sess.ID] = true
		}
		request.Target.Sessions = nil
		for _, sess := range sessions {
			if owned[sess.ID] && targeted[sess.ID] {
				request.Target.Sessions = append(request.Target.Sessions, sess)
			}
		}
		result, err = run(services, request)
		if err != nil {
			if len(result.Failed) == 0 {
				result.Failed = request.Target.Sessions
			}
			result.Notice = fmt.Sprintf("stopped %d local sessions; %d could not be checked or stopped. First error: %s", len(result.Changed), len(result.Failed), err)
			return result, err
		}
	}
	remaining, err := services.Driver.ManagedSessionIDs()
	if err != nil {
		return result, fmt.Errorf("verifying workspace shutdown: %w", err)
	}
	if len(remaining) != 0 {
		return result, fmt.Errorf("managed sessions still running after shutdown: %s", strings.Join(remaining, ", "))
	}
	result.ReleaseWorkspace = release
	return result, nil
}
