package nativemacos

import (
	"errors"
	"fmt"
	"strings"
)

// UniversalMac 的 BuildManifest 在 macOS 11–13 中只列出 DeviceClass。
// 对照 23A344、25G83 和 26B131 的 Ap,ProductType，同一机型的多个
// Erase / Update 身份共用同一块板。新增机型需从清单核对这一对字段。
var macBoards = map[string]string{
	"Macmini9,1": "j274ap", "MacBookAir10,1": "j313ap", "MacBookPro17,1": "j293ap",
	"iMac21,1": "j456ap", "iMac21,2": "j457ap", "VirtualMac2,1": "vma2macosap",
	"MacBookPro18,1": "j316sap", "MacBookPro18,2": "j316cap",
	"MacBookPro18,3": "j314sap", "MacBookPro18,4": "j314cap",
	"Mac13,1": "j375cap", "Mac13,2": "j375dap",
	"Mac14,2": "j413ap", "Mac14,3": "j473ap", "Mac14,5": "j414cap", "Mac14,6": "j416cap",
	"Mac14,7": "j493ap", "Mac14,8": "j180dap", "Mac14,9": "j414sap", "Mac14,10": "j416sap",
	"Mac14,12": "j474sap", "Mac14,13": "j475cap", "Mac14,14": "j475dap", "Mac14,15": "j415ap",
	"Mac15,3": "j504ap", "Mac15,4": "j433ap", "Mac15,5": "j434ap", "Mac15,6": "j514sap",
	"Mac15,7": "j516sap", "Mac15,8": "j514cap", "Mac15,9": "j516cap", "Mac15,10": "j514map",
	"Mac15,11": "j516map", "Mac15,12": "j613ap", "Mac15,13": "j615ap", "Mac15,14": "j575dap",
	"Mac16,1": "j604ap", "Mac16,2": "j623ap", "Mac16,3": "j624ap", "Mac16,5": "j616cap",
	"Mac16,6": "j614cap", "Mac16,7": "j616sap", "Mac16,8": "j614sap", "Mac16,9": "j575cap",
	"Mac16,10": "j773gap", "Mac16,11": "j773sap", "Mac16,12": "j713ap", "Mac16,13": "j715ap",
	"Mac17,2": "j704ap", "Mac17,3": "j813ap", "Mac17,4": "j815ap", "Mac17,5": "j700ap",
	"Mac17,6": "j716cap", "Mac17,7": "j714cap", "Mac17,8": "j716sap", "Mac17,9": "j714sap",
	"Mac17,14": "j775cap", "Mac17,15": "j775dap", "Mac17,16": "j873sap", "Mac18,5": "j873gap",
}

type manifest struct {
	version, build string
	products       []string
	identities     []identity
}

type identity struct {
	product, board, platform string
	behavior                 string
	images                   map[Component]componentRef
}

func (m manifest) validate(info *FirmwareInfo, product, board string) error {
	if strings.TrimSpace(m.version) == "" || strings.TrimSpace(m.build) == "" {
		return errors.New("BuildManifest 缺少系统版本或构建号")
	}
	byBoard := make(map[string]string)
	for _, model := range m.products {
		// 20B29 同时列出开发套件，不能将其作为 Mac 目标返回。
		switch model {
		case "ADP3,1", "ADP3,2", "iProd99,1":
			continue
		}
		device, ok := macBoards[model]
		if !ok || byBoard[device] != "" {
			return fmt.Errorf("BuildManifest 包含未知或重复的 Apple Silicon Mac 机型 %q", model)
		}
		byBoard[device] = model
		info.Products = append(info.Products, model)
		info.Boards = append(info.Boards, device)
	}
	seen := make(map[string]bool)
	for _, id := range m.identities {
		switch id.board {
		case "j273ap", "j273aap", "t485ap":
			continue
		}
		model := byBoard[id.board]
		if model == "" || id.product != "" && id.product != model || id.platform != "" && id.platform != "macosx" {
			return fmt.Errorf("BuildManifest 板型 %q 与 macOS 机型不符", id.board)
		}
		seen[id.board] = true
	}
	if len(seen) == 0 || len(seen) != len(byBoard) {
		return errors.New("BuildManifest 缺少匹配的 Apple Silicon Mac 身份")
	}
	if product != "" && byBoard[macBoards[product]] != product {
		return fmt.Errorf("IPSW 不包含所选机型 %q", product)
	}
	if board != "" && (byBoard[board] == "" || product != "" && byBoard[board] != product) {
		return fmt.Errorf("IPSW 不包含所选机型对应的板型 %q", board)
	}
	info.Version, info.Build = m.version, m.build
	return nil
}
