package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/amagioss/opentams/internal/tamsctl"
)

func newStorageCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "storage",
		Short: "Allocate storage for a flow",
	}
	cmd.AddCommand(newStorageCreateCmd())
	return cmd
}

func newStorageCreateCmd() *cobra.Command {
	var (
		flowID    string
		limit     int
		objectIDs []string
		storageID string
		presigned bool
	)
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Allocate storage (exactly one of --limit or --object-id)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateUUID("flow-id", flowID); err != nil {
				return err
			}
			f := cmd.Flags()
			hasLimit := f.Changed("limit")
			hasObjectIDs := len(objectIDs) > 0
			if hasLimit == hasObjectIDs {
				return fmt.Errorf("provide exactly one of --limit or --object-id")
			}
			if err := validateUUID("storage-id", storageID); err != nil {
				return err
			}
			client, err := clientFromCmd(cmd)
			if err != nil {
				return err
			}
			opts := tamsctl.AllocateOptions{StorageID: storageID}
			if f.Changed("presigned") {
				opts.Presigned = &presigned
			}
			raw, err := client.AllocateStorage(cmd.Context(), flowID, limit, objectIDs, opts)
			if err != nil {
				return err
			}
			return emit(cmd, raw)
		},
	}
	f := cmd.Flags()
	f.StringVar(&flowID, "flow-id", "", "flow id (required)")
	f.IntVar(&limit, "limit", 0, "number of object ids to allocate")
	f.StringArrayVar(&objectIDs, "object-id", nil, "explicit object id; repeat per id (--object-id a --object-id b)")
	f.StringVar(&storageID, "storage-id", "", "storage backend id (a UUID from 'tamsctl service storage-backends'); the default backend when not given")
	f.BoolVar(&presigned, "presigned", false, "true = presigned put_urls, false = unsigned put_urls (sent only when given; the server default is presigned)")
	_ = cmd.MarkFlagRequired("flow-id")
	return cmd
}
