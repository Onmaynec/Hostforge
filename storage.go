package main

import "fmt"

func requireSpace(path string, needed uint64) error {
	free,err := diskFree(path)
	if err != nil {
		return fmt.Errorf("cannot check available storage: %w",err)
	}
	if free < needed {
		return fmt.Errorf("insufficient free storage: %d MiB available, %d MiB needed",free>>20,(needed+(1<<20)-1)>>20)
	}
	return nil
}
