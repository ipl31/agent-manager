package lifecycle

import (
	"errors"
	"fmt"
	"slices"
)

func stopWorkspace(services Services, request Request) (result Result, err error) {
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
		sessions, err := services.Store.ListSessions(true)
		if err != nil {
			return result, fmt.Errorf("listing saved local sessions for shutdown: %w", err)
		}
		socket := services.Driver.SocketPath()
		for _, sess := range sessions {
			if (sess.TmuxSocket == "" || sess.TmuxSocket == socket) && slices.Contains(live, sess.ID) {
				request.Target.Sessions = append(request.Target.Sessions, sess)
			}
		}
		request.StopWorkspace = false
		result, err = Run(services, request)
		if err != nil {
			result.Notice = fmt.Sprintf("stopped %d local sessions; %d could not be checked or stopped. First error: %s", len(result.Changed), len(result.Failed), err)
			return result, err
		}
	}
	remaining, err := services.Driver.ManagedSessionIDs()
	if err != nil {
		return result, fmt.Errorf("verifying workspace shutdown: %w", err)
	}
	if len(remaining) != 0 {
		return result, fmt.Errorf("%d managed sessions are still running after shutdown; refresh and try again", len(remaining))
	}
	result.ReleaseWorkspace = release
	return result, nil
}
