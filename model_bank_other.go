//go:build !darwin

package main

// QuotaPort ships on macOS; never substitute a heuristic on other platforms.
func loadScorer() error                      { return errBank }
func scoreBank([][]int) ([]bankScore, error) { return nil, errBank }

func scoreCatalog(*bankCatalog, [][]int) ([]bankScore, error) { return nil, errBank }

func partialRanking(*bankCatalog, [][]int) (bankScore, error) { return bankScore{}, errBank }
