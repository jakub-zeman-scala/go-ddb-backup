# go-ddb-backup

A CLI tool to backup all AWS DynamoDB tables to a local DynamoDB instance and restore them back.

## Prerequisites

- Go 1.25+
- AWS credentials configured (default profile)
- Local DynamoDB running on `localhost:8000`
- `ENV_NAME` environment variable set to the AWS account/environment name

## Build

```bash
go build -o go-ddb-backup .
```

## Usage

```
go-ddb-backup <operation> [args]
```

### Operations

| Operation | Arguments | Description |
|-----------|-----------|-------------|
| `backup` | — | Backup all AWS DynamoDB tables to local DynamoDB |
| `restore` | `<local-table> <remote-table>` | Restore a local table back to AWS |

## Examples

### Backup all tables

Scans all tables in the AWS account and creates copies in local DynamoDB, prefixed with `ENV_NAME`:

```bash
export ENV_NAME=staging
./go-ddb-backup backup
```

This will copy every AWS table (e.g. `Users`, `Orders`) to local DynamoDB as `staging_Users`, `staging_Orders`, etc.

### Restore a table

Restore a specific local table back to AWS:

```bash
export ENV_NAME=staging
./go-ddb-backup restore staging_Users Users
```

This recreates the `Users` table in AWS with the same schema and copies all items from the local `staging_Users` table.

## How it works

1. **Backup**: Lists all tables in AWS, describes each table's schema (key schema, attributes, GSIs, LSIs), creates a matching table in local DynamoDB with the `ENV_NAME_` prefix, then scans and batch-writes all items.
2. **Restore**: Describes the local table's schema, recreates the target table in AWS, then scans and batch-writes all items from local to AWS.

Tables are created with `PAY_PER_REQUEST` billing mode. If a target table already exists, it is deleted and recreated.
