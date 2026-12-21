package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"
)

// The detector config is everything the event detectors learned and how
// they are set: the sigmoid examples (EventModel), the shape templates
// (ShapeModel) and both detectors' settings, in one JSON file that can be
// exported, passed to another machine and imported there. Every import
// first backs up the current config into detector_backups in the data
// folder.

// detectorConfigFormat names the file kind, so another JSON file is refused.
const detectorConfigFormat = "catem-detector-config"

// detectorConfigVersion is the layout version of the file.
const detectorConfigVersion = 1

// detectorBackupFolder is the backups' folder in the data folder.
const detectorBackupFolder = "detector_backups"

// DetectorConfig is the exported file: its format and version, when and by
// which app version it was written, both detectors' settings and models.
type DetectorConfig struct {
	Format        string        `json:"format"`
	Version       int           `json:"version"`
	Exported      time.Time     `json:"exported"`
	AppVersion    string        `json:"app_version"`
	EventSettings EventSettings `json:"event_settings"`
	ShapeSettings ShapeSettings `json:"shape_settings"`
	EventModel    EventModel    `json:"event_model"`
	ShapeModel    ShapeModel    `json:"shape_model"`
}

// newDetectorConfig is the config of the given settings and models, stamped
// with now.
func newDetectorConfig(settings AppSettings, eventModel EventModel, shapeModel ShapeModel,
	now time.Time) DetectorConfig {
	return DetectorConfig{Format: detectorConfigFormat, Version: detectorConfigVersion, Exported: now,
		AppVersion: appVersion, EventSettings: settings.Events, ShapeSettings: settings.Shapes,
		EventModel: eventModel, ShapeModel: shapeModel}
}

// detectorConfigFileName is the suggested name of a config written at now.
func detectorConfigFileName(now time.Time) string {
	return "catem_detector_config_" + now.Format("20060102-150405") + ".json"
}

// parseDetectorConfig reads a config file's contents; a file of another
// format or a newer version is refused.
func parseDetectorConfig(data []byte) (DetectorConfig, error) {
	var config DetectorConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return DetectorConfig{}, err
	}
	if config.Format != detectorConfigFormat {
		return DetectorConfig{}, errors.New("not a CATEM detector config file")
	}
	if config.Version > detectorConfigVersion {
		return DetectorConfig{}, errors.New("the file is from a newer app version")
	}
	return config, nil
}

// backupDetectorConfig writes config into the backup folder of directory
// and returns the backup's path.
func backupDetectorConfig(directory string, config DetectorConfig) (string, error) {
	folder := filepath.Join(directory, detectorBackupFolder)
	name := detectorConfigFileName(config.Exported)
	return filepath.Join(folder, name), writeJSONFile(folder, name, config)
}

// mergeExamples adds the incoming examples that current does not already
// have (same is the duplicate test) and orders the result by when each was
// added, oldest first, as the models expect.
func mergeExamples[Example any](current, incoming []Example, same func(first, second Example) bool,
	added func(Example) time.Time) []Example {
	merged := slices.Clone(current)
	for _, example := range incoming {
		duplicate := slices.ContainsFunc(merged, func(existing Example) bool { return same(existing, example) })
		if !duplicate {
			merged = append(merged, example)
		}
	}
	sort.SliceStable(merged, func(first, second int) bool {
		return added(merged[first]).Before(added(merged[second]))
	})
	return merged
}

// mergeDetectorModels adds incoming's examples to the two models, skipping
// those already there (same type, signal, source, span and time added).
func mergeDetectorModels(eventModel EventModel, shapeModel ShapeModel, incoming DetectorConfig) (EventModel,
	ShapeModel) {
	eventModel.Examples = mergeExamples(eventModel.Examples, incoming.EventModel.Examples,
		func(first, second EventExample) bool {
			return first.Type == second.Type && first.Signal == second.Signal && first.Source == second.Source &&
				first.Start == second.Start && first.End == second.End && first.Added.Equal(second.Added)
		}, func(example EventExample) time.Time { return example.Added })
	shapeModel.Examples = mergeExamples(shapeModel.Examples, incoming.ShapeModel.Examples,
		func(first, second ShapeExample) bool {
			return first.Type == second.Type && first.Signal == second.Signal && first.Source == second.Source &&
				first.Start == second.Start && first.End == second.End && first.Added.Equal(second.Added)
		}, func(example ShapeExample) time.Time { return example.Added })
	return eventModel, shapeModel
}

// readJSONFile reads the JSON file at path into target.
func readJSONFile(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

// writeJSONFile writes value as indented JSON to name in directory,
// creating the directory if needed.
func writeJSONFile(directory, name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, name), data, 0o644)
}

// sortedTypeNames are the distinct types of the examples in signal, sorted;
// labelOf gives an example's signal and type.
func sortedTypeNames[Example any](examples []Example, signal string,
	labelOf func(Example) (string, string)) []string {
	names := []string{}
	for _, example := range examples {
		exampleSignal, exampleType := labelOf(example)
		if exampleSignal == signal && !slices.Contains(names, exampleType) {
			names = append(names, exampleType)
		}
	}
	sort.Strings(names)
	return names
}
