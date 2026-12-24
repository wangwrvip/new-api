package setting

import (
	"fmt"
	"strconv"
	"sync"
)

var modelWeeklyShareMutex sync.RWMutex
var modelWeeklyShareEnabled = false
var modelWeeklyShareWarnPercent = 80

func GetModelWeeklyShareEnabled() bool {
	modelWeeklyShareMutex.RLock()
	defer modelWeeklyShareMutex.RUnlock()
	return modelWeeklyShareEnabled
}

func SetModelWeeklyShareEnabled(enabled bool) {
	modelWeeklyShareMutex.Lock()
	defer modelWeeklyShareMutex.Unlock()
	modelWeeklyShareEnabled = enabled
}

func GetModelWeeklyShareWarnPercent() int {
	modelWeeklyShareMutex.RLock()
	defer modelWeeklyShareMutex.RUnlock()
	return modelWeeklyShareWarnPercent
}

func CheckModelWeeklyShareWarnPercent(value string) error {
	percent, err := strconv.Atoi(value)
	if err != nil {
		return fmt.Errorf("ModelWeeklyShareWarnPercent must be an integer: %s", err.Error())
	}
	if percent < 1 || percent > 99 {
		return fmt.Errorf("ModelWeeklyShareWarnPercent must be between 1 and 99, got %d", percent)
	}
	return nil
}

func UpdateModelWeeklyShareWarnPercent(value string) error {
	if err := CheckModelWeeklyShareWarnPercent(value); err != nil {
		return err
	}
	percent, _ := strconv.Atoi(value)
	modelWeeklyShareMutex.Lock()
	defer modelWeeklyShareMutex.Unlock()
	modelWeeklyShareWarnPercent = percent
	return nil
}
