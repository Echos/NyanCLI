//go:build !gui

package main

// main は端末の TUI 版 (nyancli)。GUI 版 (nyancli-gui、ビルドタグ gui) は gui_main_windows.go の main を使う
func main() { tuiMain() }
