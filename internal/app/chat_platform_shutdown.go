package app

import (
	"context"
	"time"
)

func (a *App) closeStoreAfterPlatformDrain() error {
	if a.chatRuntime == nil {
		return a.Store.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.chatRuntime.DrainPlatform(ctx); err != nil {
		// App.Close owns this single waiter via closeOnce. Keep the database
		// available to domain calls until their actual exit.
		go func() {
			_ = a.chatRuntime.DrainPlatform(context.Background())
			_ = a.Store.Close()
		}()
		return err
	}
	return a.Store.Close()
}
