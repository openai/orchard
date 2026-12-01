package get

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cirruslabs/orchard/internal/structpath"
	"github.com/cirruslabs/orchard/pkg/client"
	v1 "github.com/cirruslabs/orchard/pkg/resource/v1"
	"github.com/dustin/go-humanize"
	"github.com/gosuri/uitable"
	"github.com/samber/lo"
	"github.com/spf13/cobra"
)

func newGetWorkerCommand() *cobra.Command {
	var showUsage bool
	command := &cobra.Command{
		Use:   "worker NAME",
		Short: "Retrieve a worker and it's fields",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGetWorker(cmd, args, showUsage)
		},
		Args: cobra.ExactArgs(1),
	}
	command.Flags().BoolVar(&showUsage, "show-usage", false, "show advertised, reserved and available resources")

	return command
}

func runGetWorker(cmd *cobra.Command, args []string, showUsage bool) error {
	name := args[0]

	client, err := client.New()
	if err != nil {
		return err
	}

	// Ability to retrieve resource fields (e.g. "orchard get worker dev-mini/name")
	splits := strings.Split(name, "/")
	var path []string
	if len(splits) > 1 {
		name = splits[0]
		path = splits[1:]
	}

	worker, err := client.Workers().Get(cmd.Context(), name)
	if err != nil {
		return err
	}

	// Ability to retrieve resource fields (e.g. "orchard get worker dev-mini/name")
	if len(path) != 0 {
		result, ok := structpath.Lookup(*worker, path)
		if !ok {
			return fmt.Errorf("%w: failed to find the specified field \"%s\" or the field is not a string",
				ErrGetFailed, strings.Join(path, "/"))
		}

		_, err = fmt.Fprintln(cmd.OutOrStdout(), result)
		return err
	}

	table := uitable.New()
	table.Wrap = true

	table.AddRow("Name", worker.Name)

	createdAtInfo := humanize.RelTime(worker.CreatedAt, time.Now(), "ago", "in the future")
	table.AddRow("Created", createdAtInfo)

	lastSeenInfo := humanize.RelTime(worker.LastSeen, time.Now(), "ago", "in the future")
	table.AddRow("Last seen", lastSeenInfo)

	table.AddRow("Machine ID", worker.MachineID)
	table.AddRow("Scheduling paused", worker.SchedulingPaused)
	table.AddRow("Default CPU", worker.DefaultCPU)
	table.AddRow("Default memory", worker.DefaultCPU)

	if !showUsage {
		resourcesInfo := strings.Join(lo.MapToSlice(worker.Resources, func(key string, value uint64) string {
			return fmt.Sprintf("%s: %d", key, value)
		}), "\n")
		table.AddRow("Resources", nonEmptyOrNone(resourcesInfo))
	}

	labelsInfo := strings.Join(lo.MapToSlice(worker.Labels, func(key string, value string) string {
		return fmt.Sprintf("%s: %s", key, value)
	}), "\n")
	table.AddRow("Labels", nonEmptyOrNone(labelsInfo))

	if showUsage {
		vms, err := client.VMs().FindForWorker(cmd.Context(), worker.Name)
		if err != nil {
			return err
		}

		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n\n%s\n", table, workerResourceUsage(worker.Resources, vms))
		return err
	}

	_, err = fmt.Fprintln(cmd.OutOrStdout(), table)
	return err
}

func workerResourceUsage(advertised v1.Resources, vms []v1.VM) *uitable.Table {
	reserved := v1.Resources{}
	for _, vm := range vms {
		if vm.IsScheduled() {
			reserved.Add(vm.Resources)
		}
	}

	available := advertised.Subtracted(reserved)
	table := uitable.New()
	table.AddRow("Resource", "Advertised", "Reserved", "Available")
	for _, name := range slices.Sorted(maps.Keys(available)) {
		displayName := strconv.Quote(name)
		// Keep delimiters when table padding could hide the name or its outer spaces.
		if name != "" && strings.TrimSpace(name) == name {
			displayName = displayName[1 : len(displayName)-1]
		}
		table.AddRow(displayName, advertised[name], reserved[name], available[name])
	}
	return table
}
