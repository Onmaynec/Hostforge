package main

import "fmt"

func requireSpace(path string, needed uint64) error {
	free,err := diskFree(path)
	if err != nil {
		return fmt.Errorf("Не удалось проверить свободное место: %w",err)
	}
	if free < needed {
		return fmt.Errorf("Недостаточно места: доступно %d МиБ, требуется %d МиБ",free>>20,(needed+(1<<20)-1)>>20)
	}
	return nil
}
