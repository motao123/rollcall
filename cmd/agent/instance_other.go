//go:build !windows

package main

// 非 Windows 平台由 systemd / 手动管理单实例，不需要也不应引入额外互斥。
func acquireInstance(string) (release func(), existed bool, err error) {
	return func() {}, false, nil
}
