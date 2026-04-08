package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/spf13/cobra"
)

func main() {
	rootCmd := &cobra.Command{
		Use:   "go-ddb-backup",
		Short: "Backup and restore DynamoDB tables between AWS and local DynamoDB",
	}

	backupCmd := &cobra.Command{
		Use:   "backup",
		Short: "Backup all AWS tables to local DynamoDB",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			ctx, awsClient, localClient, envName := setup()

			tables, err := listAllTables(ctx, awsClient)
			if err != nil {
				log.Fatalf("failed to list tables: %v", err)
			}
			log.Printf("found %d tables in AWS", len(tables))

			for _, tableName := range tables {
				localTableName := envName + "_" + tableName
				log.Printf("backing up %s -> %s", tableName, localTableName)

				if err := backupTable(ctx, awsClient, localClient, tableName, localTableName); err != nil {
					log.Printf("ERROR backing up table %s: %v", tableName, err)
				}
			}
			log.Println("backup complete")
		},
	}

	restoreCmd := &cobra.Command{
		Use:   "restore <local-table> <remote-table>",
		Short: "Restore a local table to AWS",
		Args:  cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			ctx, awsClient, localClient, _ := setup()

			localTable := strings.TrimSpace(args[0])
			remoteTable := strings.TrimSpace(args[1])

			log.Printf("restoring %s -> %s", localTable, remoteTable)
			if err := restoreTable(ctx, localClient, awsClient, localTable, remoteTable); err != nil {
				log.Fatalf("ERROR restoring table %s: %v", localTable, err)
			}
			log.Println("restore complete")
		},
	}

	rootCmd.AddCommand(backupCmd, restoreCmd)
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

func setup() (context.Context, *dynamodb.Client, *dynamodb.Client, string) {
	envName := os.Getenv("ENV_NAME")
	if envName == "" {
		log.Fatal("ENV_NAME environment variable is not set")
	}

	ctx := context.Background()

	awsCfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatalf("unable to load AWS config: %v", err)
	}
	awsClient := dynamodb.NewFromConfig(awsCfg)

	localCfg, err := config.LoadDefaultConfig(ctx,
		config.WithRegion("us-east-1"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("dummy", "dummy", "")),
	)
	if err != nil {
		log.Fatalf("unable to load local config: %v", err)
	}
	localClient := dynamodb.NewFromConfig(localCfg, func(o *dynamodb.Options) {
		o.BaseEndpoint = aws.String("http://localhost:8000")
	})

	return ctx, awsClient, localClient, envName
}

func listAllTables(ctx context.Context, client *dynamodb.Client) ([]string, error) {
	var tables []string
	var lastTable *string

	for {
		out, err := client.ListTables(ctx, &dynamodb.ListTablesInput{
			ExclusiveStartTableName: lastTable,
		})
		if err != nil {
			return nil, err
		}
		tables = append(tables, out.TableNames...)
		if out.LastEvaluatedTableName == nil {
			break
		}
		lastTable = out.LastEvaluatedTableName
	}
	return tables, nil
}

func backupTable(ctx context.Context, src, dst *dynamodb.Client, srcTable, dstTable string) error {
	// Describe source table
	desc, err := src.DescribeTable(ctx, &dynamodb.DescribeTableInput{
		TableName: &srcTable,
	})
	if err != nil {
		return fmt.Errorf("describe table %s: %w", srcTable, err)
	}

	// Create table in local DDB
	if err := createLocalTable(ctx, dst, dstTable, desc.Table); err != nil {
		return fmt.Errorf("create local table %s: %w", dstTable, err)
	}

	// Scan and copy all items
	count, err := copyItems(ctx, src, dst, srcTable, dstTable)
	if err != nil {
		return fmt.Errorf("copy items for %s: %w", srcTable, err)
	}
	log.Printf("  copied %d items from %s", count, srcTable)
	return nil
}

func createLocalTable(ctx context.Context, client *dynamodb.Client, tableName string, desc *types.TableDescription) error {
	// Check if table already exists
	_, err := client.DescribeTable(ctx, &dynamodb.DescribeTableInput{
		TableName: &tableName,
	})
	if err == nil {
		log.Printf("  table %s already exists, skipping creation", tableName)
		return nil
	}

	input := &dynamodb.CreateTableInput{
		TableName:            &tableName,
		KeySchema:            desc.KeySchema,
		AttributeDefinitions: desc.AttributeDefinitions,
		BillingMode:          types.BillingModePayPerRequest,
	}

	// Add GSIs if any
	if len(desc.GlobalSecondaryIndexes) > 0 {
		for _, gsi := range desc.GlobalSecondaryIndexes {
			input.GlobalSecondaryIndexes = append(input.GlobalSecondaryIndexes, types.GlobalSecondaryIndex{
				IndexName: gsi.IndexName,
				KeySchema: gsi.KeySchema,
				Projection: &types.Projection{
					ProjectionType:   gsi.Projection.ProjectionType,
					NonKeyAttributes: gsi.Projection.NonKeyAttributes,
				},
			})
		}
	}

	// Add LSIs if any
	if len(desc.LocalSecondaryIndexes) > 0 {
		for _, lsi := range desc.LocalSecondaryIndexes {
			input.LocalSecondaryIndexes = append(input.LocalSecondaryIndexes, types.LocalSecondaryIndex{
				IndexName: lsi.IndexName,
				KeySchema: lsi.KeySchema,
				Projection: &types.Projection{
					ProjectionType:   lsi.Projection.ProjectionType,
					NonKeyAttributes: lsi.Projection.NonKeyAttributes,
				},
			})
		}
	}

	_, err = client.CreateTable(ctx, input)
	if err != nil {
		return fmt.Errorf("create table: %w", err)
	}

	// Wait for table to become active
	for {
		out, err := client.DescribeTable(ctx, &dynamodb.DescribeTableInput{
			TableName: &tableName,
		})
		if err != nil {
			return fmt.Errorf("waiting for table %s: %w", tableName, err)
		}
		if out.Table.TableStatus == types.TableStatusActive {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}

	log.Printf("  created table %s", tableName)
	return nil
}

func copyItems(ctx context.Context, src, dst *dynamodb.Client, srcTable, dstTable string) (int, error) {
	total := 0
	var lastKey map[string]types.AttributeValue

	for {
		scanOut, err := src.Scan(ctx, &dynamodb.ScanInput{
			TableName:         &srcTable,
			ExclusiveStartKey: lastKey,
		})
		if err != nil {
			return total, fmt.Errorf("scan: %w", err)
		}

		// BatchWriteItem in chunks of 25
		for i := 0; i < len(scanOut.Items); i += 25 {
			end := i + 25
			if end > len(scanOut.Items) {
				end = len(scanOut.Items)
			}
			batch := scanOut.Items[i:end]

			var requests []types.WriteRequest
			for _, item := range batch {
				requests = append(requests, types.WriteRequest{
					PutRequest: &types.PutRequest{Item: item},
				})
			}

			_, err := dst.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
				RequestItems: map[string][]types.WriteRequest{
					dstTable: requests,
				},
			})
			if err != nil {
				return total, fmt.Errorf("batch write: %w", err)
			}
			total += len(batch)
		}

		if scanOut.LastEvaluatedKey == nil {
			break
		}
		lastKey = scanOut.LastEvaluatedKey
	}

	return total, nil
}

func restoreTable(ctx context.Context, src, dst *dynamodb.Client, srcTable, dstTable string) error {
	// Describe local table
	desc, err := src.DescribeTable(ctx, &dynamodb.DescribeTableInput{
		TableName: &srcTable,
	})
	if err != nil {
		return fmt.Errorf("describe local table %s: %w", srcTable, err)
	}

	// Create table in AWS (recreate if exists)
	if err := createLocalTable(ctx, dst, dstTable, desc.Table); err != nil {
		return fmt.Errorf("create remote table %s: %w", dstTable, err)
	}

	// Copy items from local to AWS, skipping existing
	count, skipped, err := restoreItems(ctx, src, dst, srcTable, dstTable, desc.Table.KeySchema)
	if err != nil {
		return fmt.Errorf("copy items for %s: %w", srcTable, err)
	}
	log.Printf("  restored %d items to %s (%d skipped)", count, dstTable, skipped)
	return nil
}

func restoreItems(ctx context.Context, src, dst *dynamodb.Client, srcTable, dstTable string, keySchema []types.KeySchemaElement) (int, int, error) {
	var keyAttrs []string
	for _, ks := range keySchema {
		keyAttrs = append(keyAttrs, *ks.AttributeName)
	}

	total := 0
	skipped := 0
	var lastKey map[string]types.AttributeValue

	for {
		scanOut, err := src.Scan(ctx, &dynamodb.ScanInput{
			TableName:         &srcTable,
			ExclusiveStartKey: lastKey,
		})
		if err != nil {
			return total, skipped, fmt.Errorf("scan: %w", err)
		}

		var itemsToWrite []map[string]types.AttributeValue
		for _, item := range scanOut.Items {
			key := make(map[string]types.AttributeValue)
			for _, attr := range keyAttrs {
				key[attr] = item[attr]
			}

			getOut, err := dst.GetItem(ctx, &dynamodb.GetItemInput{
				TableName: &dstTable,
				Key:       key,
			})
			if err != nil {
				return total, skipped, fmt.Errorf("get item: %w", err)
			}
			if getOut.Item != nil {
				var parts []string
				for _, attr := range keyAttrs {
					parts = append(parts, fmt.Sprintf("%s=%s", attr, formatAttrValue(key[attr])))
				}
				log.Printf("  WARNING: item already exists in %s, skipping (%s)", dstTable, strings.Join(parts, ", "))
				skipped++
				continue
			}
			itemsToWrite = append(itemsToWrite, item)
		}

		for i := 0; i < len(itemsToWrite); i += 25 {
			end := i + 25
			if end > len(itemsToWrite) {
				end = len(itemsToWrite)
			}
			batch := itemsToWrite[i:end]

			var requests []types.WriteRequest
			for _, item := range batch {
				requests = append(requests, types.WriteRequest{
					PutRequest: &types.PutRequest{Item: item},
				})
			}

			_, err := dst.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
				RequestItems: map[string][]types.WriteRequest{
					dstTable: requests,
				},
			})
			if err != nil {
				return total, skipped, fmt.Errorf("batch write: %w", err)
			}
			total += len(batch)
		}

		if scanOut.LastEvaluatedKey == nil {
			break
		}
		lastKey = scanOut.LastEvaluatedKey
	}

	return total, skipped, nil
}

func formatAttrValue(av types.AttributeValue) string {
	switch v := av.(type) {
	case *types.AttributeValueMemberS:
		return v.Value
	case *types.AttributeValueMemberN:
		return v.Value
	default:
		return fmt.Sprintf("%v", av)
	}
}
