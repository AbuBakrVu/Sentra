package main

const platformUsage = ""

func defaultConfigPath() string { return "/etc/sentra/agent.json" }

func platformCommand(_, _ string) bool { return false }
