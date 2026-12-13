package host

import "fmt"

func vulkanICDCheck(count int) Check {
	check := Check{Name: "Vulkan ICD", Available: count > 0, Detail: fmt.Sprintf("检测到 %d 项 Vulkan 驱动配置，显卡与软件渲染模式将在引擎启动时确认", count)}
	if count == 0 {
		check.State, check.Blocking = "missing", true
		check.Detail = "未找到 Vulkan ICD 配置；请安装 Vulkan loader 和显卡驱动后重新检测"
	} else {
		check.State = "available"
	}
	return check
}

func vulkanLoaderCheck(available bool) Check {
	check := Check{Name: "Vulkan 加载器", Available: available}
	if available {
		check.State = "available"
		check.Detail = "Vulkan 加载器可用；实际 GPU 特性在引擎初始化时验证"
	} else {
		check.State, check.Blocking = "missing", true
		check.Detail = "未找到 Vulkan 加载器；请安装显卡厂商驱动后重新检测"
	}
	return check
}
