//go:build windows

package ui

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// TestSingleInstanceSameProcess 验证同一进程内第二次申请同一个名字会被判定为「已存在」。
//
// 命名互斥体是内核对象，第二个 CreateMutexW 调用会返回 ERROR_ALREADY_EXISTS，
// 这正是「第二个实例必须退出」的判据。
func TestSingleInstanceSameProcess(t *testing.T) {
	name := `Local\RvtTest-Same-` + strconv.Itoa(os.Getpid())

	already, release := AcquireSingleInstance(name)
	if already {
		t.Fatalf("首次申请不应判定为已存在")
	}
	defer release()

	again, release2 := AcquireSingleInstance(name)
	defer release2()
	if !again {
		t.Fatalf("第二次申请同一名字应判定为已存在")
	}
}

// TestSingleInstanceCrossProcess 验证跨进程判据。
//
// 父测试持有锁，然后用同一个测试二进制起一个子进程去申请同名互斥体，
// 子进程应输出 ALREADY。这覆盖了真实场景：第一个实例还没监听端口时，
// 第二个实例也必须被挡住。
func TestSingleInstanceCrossProcess(t *testing.T) {
	name := `Local\RvtTest-Cross-` + strconv.Itoa(os.Getpid())

	already, release := AcquireSingleInstance(name)
	if already {
		t.Fatalf("首次申请不应判定为已存在")
	}
	defer release()

	cmd := exec.Command(os.Args[0], "-test.run=TestSingleInstanceHelper", "-test.v=false")
	cmd.Env = append(os.Environ(),
		"RVT_SI_HELPER=1",
		"RVT_SI_NAME="+name,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("子进程执行失败: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ALREADY") {
		t.Fatalf("子进程应判定为已存在，实际输出:\n%s", out)
	}
}

// TestSingleInstanceHelper 是上面跨进程测试的子进程入口。
//
// 直接跑 go test 时它什么都不做（没有 RVT_SI_HELPER 环境变量）。
func TestSingleInstanceHelper(t *testing.T) {
	if os.Getenv("RVT_SI_HELPER") == "" {
		t.Skip("仅作为子进程辅助入口")
	}
	already, _ := AcquireSingleInstance(os.Getenv("RVT_SI_NAME"))
	if already {
		fmt.Println("ALREADY")
	} else {
		fmt.Println("FREE")
	}
}
