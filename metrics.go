package main

import (
	"runtime"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
)

func (s server) metrics(c fiber.Ctx) error {
	result := fiber.Map{"cpu": nil, "memory": nil, "storage": nil, "os": runtime.GOOS}
	if values, err := cpu.Percent(250*time.Millisecond, false); err == nil && len(values) > 0 {
		result["cpu"] = values[0]
	}
	if v, err := mem.VirtualMemory(); err == nil {
		result["memory"] = v.UsedPercent
	}
	if v, err := disk.Usage(s.dataDir); err == nil {
		result["storage"] = v.UsedPercent
	}
	return c.JSON(result)
}
