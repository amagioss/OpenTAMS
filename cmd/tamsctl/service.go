package main

import "github.com/spf13/cobra"

func newServiceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "Query the service",
	}
	cmd.AddCommand(newServiceStorageBackendsCmd())
	return cmd
}

func newServiceStorageBackendsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "storage-backends",
		Short: "List the storage backends of the service",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := clientFromCmd(cmd)
			if err != nil {
				return err
			}
			raw, err := client.ListStorageBackends(cmd.Context())
			if err != nil {
				return err
			}
			return emit(cmd, raw)
		},
	}
}
