package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func isDeploymentRoot(path string) bool {
	required := []string{
		filepath.Join("scripts", "start-opt123.ps1"),
		filepath.Join("runtime", "mianshi-opt123.exe"),
		filepath.Join("opt123-candidate", "backend"),
		filepath.Join("opt123-candidate", "frontend"),
	}
	for _, rel := range required {
		if _, err := os.Stat(filepath.Join(path, rel)); err != nil {
			return false
		}
	}
	return true
}

func walkUp(start string) (string, bool) {
	path, err := filepath.Abs(start)
	if err != nil {
		return "", false
	}
	for {
		if isDeploymentRoot(path) {
			return path, true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", false
		}
		path = parent
	}
}

func findDeploymentRoot() (string, error) {
	if configured := os.Getenv("OPT123_DEPLOY_ROOT"); configured != "" {
		path, err := filepath.Abs(configured)
		if err != nil || !isDeploymentRoot(path) {
			return "", errors.New("OPT123_DEPLOY_ROOT 指向的不是有效的完整版部署目录")
		}
		return path, nil
	}
	if executable, err := os.Executable(); err == nil {
		if resolved, resolveErr := filepath.EvalSymlinks(executable); resolveErr == nil {
			executable = resolved
		}
		if root, ok := walkUp(filepath.Dir(executable)); ok {
			return root, nil
		}
	}
	if workingDirectory, err := os.Getwd(); err == nil {
		if root, ok := walkUp(workingDirectory); ok {
			return root, nil
		}
	}
	return "", errors.New("未找到完整版部署目录；请设置 OPT123_DEPLOY_ROOT")
}

func findPowerShell() (string, error) {
	for _, name := range []string{"powershell.exe", "pwsh.exe"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("未找到 PowerShell")
}

func main() {
	root, err := findDeploymentRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败：", err)
		os.Exit(1)
	}
	shell, err := findPowerShell()
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败：", err)
		os.Exit(1)
	}

	script := filepath.Join(root, "scripts", "start-opt123.ps1")
	command := exec.Command(
		shell,
		"-NoProfile",
		"-ExecutionPolicy", "Bypass",
		"-File", script,
	)
	command.Dir = root
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr

	fmt.Printf("正在启动完整版系统，部署目录：%s\n", root)
	if err := command.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "完整版系统启动失败：", err)
		os.Exit(1)
	}

	fmt.Println()
	fmt.Println("完整版系统已启动。")
	fmt.Println("浏览器入口：http://127.0.0.1:13022/login")
	fmt.Println("dudu2 转发：ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:13022:127.0.0.1:13022 <FudanLab的SSH别名>")
	fmt.Println("停止命令：D:\\Liuhongyu\\others\\miashiba\\deploy-opt123-20261219\\scripts\\stop-opt123.ps1")
}
