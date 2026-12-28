package cli

import "github.com/andreyvit/rocketwind"

type bannerCache struct {
	input, output       string
	inputMap, outputMap *rocketwind.SourceMap
	banner              string
}

func (c *bannerCache) run(banner, input string, inputMap *rocketwind.SourceMap) (string, *rocketwind.SourceMap) {
	if banner == "" {
		return input, inputMap
	}
	if banner != c.banner || input != c.input || inputMap != c.inputMap {
		c.input, c.inputMap = input, inputMap
		c.output, c.outputMap = banner+input, nil
		if inputMap != nil {
			copy := *inputMap
			copy.Mappings = ";" + copy.Mappings
			c.outputMap = &copy
		}
		c.banner = banner
	}
	return c.output, c.outputMap
}
