//go:build !windows && !darwin

package main

import (
	"context"
	"errors"
)

func cleanupPlatformUpdateArtifacts(_ string) {}

func preparePlatformClientUpdate(_ context.Context, _ string, _ AutoUpdateRequest) (*pendingUpdateState, error) {
	return nil, errors.New("当前平台暂不支持客户端本体自动更新")
}

func applyPlatformClientUpdate(_ string, _ pendingUpdateState, _ bool) error {
	return errors.New("当前平台暂不支持客户端本体自动更新")
}
