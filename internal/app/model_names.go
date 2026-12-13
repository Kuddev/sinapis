package app

// modelName maps known ProductType identifiers for presentation. The raw
// identifier remains in requests so firmware selection stays unambiguous.
func modelName(productType string) string {
	if productType == "iPhone17,3" {
		return "iPhone 16"
	}
	return productType
}
