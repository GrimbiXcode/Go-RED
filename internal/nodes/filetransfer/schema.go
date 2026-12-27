package filetransfer

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func when(property string, values ...string) *registry.Condition {
	return &registry.Condition{Property: property, Values: values}
}

func placeProperty(kind string) registry.Property {
	label := map[string]string{kindSFTP: "Server", kindS3: "Bucket"}[kind]
	return registry.Property{Type: "string", Default: "", Label: label, Order: 1, Widget: registry.WidgetNodeSelect, NodeTypes: []string{configTypes[kind]}}
}

func formatProperty(order int, none bool) registry.Property {
	p := registry.Property{Type: "string", Default: asBuffer, Label: "Payload", Order: order, Widget: registry.WidgetSelect, Options: []registry.Option{
		{Value: asBuffer, Label: "Buffer"}, {Value: asText, Label: "Text (UTF-8)"}, {Value: asANSI, Label: "Text (Windows-1252, ANSI)"}}}
	if none {
		p.Options = append(p.Options, registry.Option{Value: asNone, Label: "Only the name, do not read it"})
	}
	return p
}

func workSchema(kind string) registry.Schema {
	name := func(value map[string]any, p registry.Property) registry.Property {
		p.Type, p.Widget, p.Default = "object", registry.WidgetTypedInput, value
		p.TypedInput = &registry.TypedInputOptions{Types: registry.ValueTypes, Default: value["type"].(string)}
		return p
	}
	operations := []registry.Option{{Value: opWrite, Label: "Write a file"}, {Value: opRead, Label: "Read a file"}, {Value: opList, Label: "List a folder"}, {Value: opMove, Label: "Move or rename a file"}, {Value: opRemove, Label: "Remove a file"}}
	if kind == kindS3 {
		operations = append(operations, registry.Option{Value: opLink, Label: "Make a link to download a file"})
	}
	properties := map[string]registry.Property{
		"place":     placeProperty(kind),
		"operation": {Type: "string", Default: opWrite, Label: "Operation", Order: 2, Widget: registry.WidgetSelect, Options: operations},
		"filename":  name(map[string]any{"type": "msg", "path": "filename"}, registry.Property{Label: "File, or folder to list", Order: 3, Placeholder: "orders/today.csv"}),
		"to":        name(map[string]any{"type": "str", "value": ""}, registry.Property{Label: "New name", Order: 4, Placeholder: "done/today.csv", VisibleWhen: when("operation", opMove)}),
		"format":    formatProperty(5, false),
		"pattern":   {Type: "string", Default: "", Label: "Only files named", Order: 6, Widget: registry.WidgetText, Placeholder: "*.csv, *.xml", VisibleWhen: when("operation", opList)},
		"deep":      {Type: "boolean", Default: false, Label: "Also in subfolders", Order: 7, Widget: registry.WidgetBoolean, VisibleWhen: when("operation", opList)},
		"replace":   {Type: "boolean", Default: true, Label: "Replace a file with this name", Order: 8, Widget: registry.WidgetBoolean, Description: "Otherwise that is an error", VisibleWhen: when("operation", opWrite, opMove)},
		"maxMB":     {Type: "number", Default: 50.0, Min: base.FloatPtr(0), Label: "Size at most (MB)", Order: 11, Widget: registry.WidgetNumber, VisibleWhen: when("operation", opRead)},
		"timeoutMs": {Type: "number", Default: 60000.0, Min: base.FloatPtr(1), Label: "Time limit", Order: 13, Widget: registry.WidgetDuration, Unit: "ms", Description: "For the whole transfer"},
	}
	format := properties["format"]
	format.VisibleWhen = when("operation", opWrite, opRead)
	properties["format"] = format
	if kind == kindSFTP {
		properties["complete"] = registry.Property{Type: "boolean", Default: true, Label: "Show the file only when it is complete", Order: 9, Widget: registry.WidgetBoolean,
			Description: "It has another name until then", VisibleWhen: when("operation", opWrite)}
	} else {
		properties["contentType"] = registry.Property{Type: "string", Default: "", Label: "Content type", Order: 10, Widget: registry.WidgetText, Placeholder: "text/csv", VisibleWhen: when("operation", opWrite)}
		properties["validMs"] = registry.Property{Type: "number", Default: 3600000.0, Min: base.FloatPtr(1000), Max: base.FloatPtr(7 * 86400000), Label: "The link is valid for", Order: 12, Widget: registry.WidgetDuration, Unit: "ms", VisibleWhen: when("operation", opLink)}
	}
	schema := base.AddBuffer(registry.Schema{Properties: properties, Required: []string{"place"}}, 20, false)
	buffer := schema.Properties[base.BufferProperty]
	buffer.VisibleWhen = when("operation", opWrite)
	schema.Properties[base.BufferProperty] = buffer
	return schema
}

// buffer is the buffer of a node that writes; the others have none.
func buffer(config map[string]any) map[string]any {
	if base.Config(config).String("operation", opWrite) != opWrite {
		return nil
	}
	return base.Buffer(func(base.Config) int { return 1 })(config)
}

func incomingSchema(kind string) registry.Schema {
	properties := map[string]registry.Property{
		"place":        placeProperty(kind),
		"folder":       {Type: "string", Default: "", Label: "Folder", Order: 2, Widget: registry.WidgetText, Placeholder: "orders"},
		"pattern":      {Type: "string", Default: "", Label: "Only files named", Order: 3, Widget: registry.WidgetText, Placeholder: "*.csv, *.xml"},
		"deep":         {Type: "boolean", Default: false, Label: "Also in subfolders", Order: 4, Widget: registry.WidgetBoolean},
		"everyMs":      {Type: "number", Default: 30000.0, Min: base.FloatPtr(1000), Label: "Look every", Order: 5, Widget: registry.WidgetDuration, Unit: "ms"},
		"format":       formatProperty(7, true),
		"then":         {Type: "string", Default: thenMove, Label: "Then", Order: 8, Widget: registry.WidgetSelect, Options: []registry.Option{{Value: thenMove, Label: "Move the file to a folder"}, {Value: thenRemove, Label: "Remove the file"}, {Value: thenKeep, Label: "Leave it there and remember it"}}},
		"doneFolder":   {Type: "string", Default: "done", Label: "Folder for files that are done", Order: 9, Widget: registry.WidgetText, Placeholder: "done", VisibleWhen: when("then", thenMove)},
		"failedFolder": {Type: "string", Default: "", Label: "Folder for files that failed", Order: 10, Widget: registry.WidgetText, Placeholder: "failed", Description: "Empty: they stay where they are"},
		"confirm": {Type: "string", Default: confirmNext, Label: "A file is done when", Group: "Safety", Order: 11, Widget: registry.WidgetSelect, Options: []registry.Option{
			{Value: confirmNext, Label: "the next node is through with it"}, {Value: confirmNodes, Label: "a chosen node is through with it"}}},
		"nodes":     {Type: "array", Default: []any{}, Label: "Nodes", Group: "Safety", Order: 12, Widget: registry.WidgetNodeSelect, Multiple: true, VisibleWhen: when("confirm", confirmNodes)},
		"attempts":  {Type: "number", Default: 5.0, Min: base.FloatPtr(0), Label: "Attempts", Group: "Safety", Order: 13, Widget: registry.WidgetNumber, Description: "Then the file has failed. 0: until it works"},
		"timeoutMs": {Type: "number", Default: 300000.0, Min: base.FloatPtr(1), Label: "Time limit", Group: "Safety", Order: 14, Widget: registry.WidgetDuration, Unit: "ms", Description: "For a transfer, and for the chosen nodes"},
		"maxMB":     {Type: "number", Default: 50.0, Min: base.FloatPtr(0), Label: "Size at most (MB)", Group: "Safety", Order: 15, Widget: registry.WidgetNumber, Description: "A larger file has failed"},
		"store": {Type: "string", Default: "", Label: "Context store", Placeholder: "default", Group: "Safety", Order: 16, Widget: registry.WidgetText,
			Description: "one on disk knows the files after a restart"},
	}
	if kind == kindSFTP {
		properties["settle"] = registry.Property{Type: "boolean", Default: true, Label: "Wait until a file no longer grows", Order: 6, Widget: registry.WidgetBoolean,
			Description: "It must look the same twice"}
	}
	return registry.Schema{Properties: properties, Required: []string{"place"}}
}

const (
	sftpFolders = "**Folders** begin at the folder of the connection. If it has none, they begin where the server puts the user after the login, or with `/` at the top. `..` is not allowed."
	s3Folders   = "**Folders** begin at the folder of the connection, or at the top of the bucket. `..` is not allowed."
)

func workHelp(kind string) string {
	help := "**Works with files" + map[string]string{kindSFTP: " on an SFTP server", kindS3: " in an S3 bucket"}[kind] + "**, for example to hand orders over to an ERP system.\n\n" +
		"- *Write*: `msg.payload` is the content. Text is written as it is or in Windows-1252, an object as JSON, a buffer byte by byte. Folders that are missing are made.\n" +
		"- *Read*: `msg.payload` becomes the content.\n" +
		"- *List*: `msg.payload` becomes an array with `filename`, `file` (the name alone), `size`, `modified` (ms) and `folder` for each entry. Files with a dot in front are left out unless the pattern begins with one.\n" +
		"- *Move*: also gives a file another name. `msg.filename` is the new one.\n" +
		"- *Remove*: a file that is not there is no error.\n"
	if kind == kindS3 {
		help += "- *Link*: `msg.payload` becomes an address where everybody who has it can download the file until it ends, at most seven days. The node does not check whether the file exists.\n"
	}
	help += "\n"
	folders := s3Folders
	if kind == kindSFTP {
		folders = sftpFolders
		help += "**No half files.** A file is written under a name with a dot in front and `.part` at the end, and gets its own when it is complete, so nobody reads it too early. Turn that off only if the server does not let you rename files.\n\n"
	}
	return help + folders + " If the name comes from outside, give the connection a folder: nothing leaves it.\n\n" + base.BufferHelp + base.NetworkHelp
}

func incomingHelp(kind string) string {
	help := "**Hands over each new file once** and then moves or removes it. The node looks into the folder regularly.\n\n" +
		"The message has the content in `msg.payload`, the path in `msg.filename`, the name in `msg.file`, `msg.size`, `msg.modified` (ms) and `msg.attempt`. Files come one after the other, the oldest first.\n\n"
	if kind == kindSFTP {
		help += "**Files that somebody is still writing**: a file must have the same size and time in two looks, so it comes one look later. If the other side writes under another name first and renames the file, turn that off. Files with a dot in front are left out unless the pattern begins with one.\n\n"
	}
	folders := s3Folders
	if kind == kindSFTP {
		folders = sftpFolders
	}
	return help + "**When a file is done.** As standard when the next node is through with it. If several nodes work on it, choose the last one, for example the one that stores the rows; if a file makes many messages, the first one that is stored counts. If a node fails on the file, it comes again after a pause that grows, and other files go on. After the last attempt it goes to the folder for files that failed, or stays and is left alone until it changes.\n\n" +
		"**Twice.** A file can come again after a crash, or if the server is away just when the file should be moved. Give the target a key, or put `deduplicate` behind this node.\n\n" +
		"**Leave it there** remembers name, size and time of every file. That needs a context store on disk, or all files come again after a restart. A file with other content but the same size and the same second is not noticed.\n\n" +
		"If the folder for files that are done has one with this name already, the new one gets the time in its name.\n\n" + folders + "\n\n" + base.NetworkHelp
}

func register(meta registry.NodeMetadata, factory registry.NodeFactory) {
	meta.ID = meta.Type
	if err := registry.GetGlobalRegistry().RegisterFactory(meta.Type, factory, meta); err != nil {
		panic(err)
	}
}

func init() {
	for kind, name := range map[string]string{kindSFTP: "SFTP", kindS3: "S3"} {
		where := map[string]string{kindSFTP: "an SFTP server", kindS3: "an S3 bucket"}[kind]
		tags := []string{kind, "file", "transfer", "erp", "exchange", "csv", "ftp"}
		if kind == kindS3 {
			tags = []string{kind, "file", "transfer", "bucket", "object", "storage", "aws", "minio", "cloud"}
		}
		register(registry.NodeMetadata{
			Type: kind, Name: name, Description: "Writes, reads, lists and moves files on " + where, Category: "storage", Icon: "folder-sync", Tags: tags,
			Inputs:       []registry.Port{{ID: "input", Name: "Input", Description: "The content or the name of a file", Required: true}},
			Outputs:      []registry.Port{{ID: "output", Name: "Output", Description: "The message, once it is done"}},
			Buffer:       buffer,
			ConfigSchema: workSchema(kind), Help: workHelp(kind),
		}, func() registry.Node { return &Work{kind: kind} })
		register(registry.NodeMetadata{
			Type: kind + " in", Name: name + " in", Description: "Hands over each new file of " + where, Category: "storage", Icon: "folder-input", Tags: append([]string{"watch", "poll", "import"}, tags...),
			Outputs:      []registry.Port{{ID: "output", Name: "Output", Description: "A new file"}},
			ConfigSchema: incomingSchema(kind), Help: incomingHelp(kind),
		}, func() registry.Node { return &Incoming{kind: kind} })
	}
	register(registry.NodeMetadata{
		Type: configTypes[kindSFTP], Name: "SFTP server", Description: "A server with files over SSH", Category: "config", Icon: "server", Tags: []string{"config", "sftp", "ssh", "file", "ftp"},
		ConfigSchema: registry.Schema{Required: []string{"host", "user"}, Properties: map[string]registry.Property{
			"host":       {Type: "string", Default: "", Label: "Server", Order: 1, Widget: registry.WidgetText, Placeholder: "sftp.example.com"},
			"port":       {Type: "number", Default: 22.0, Min: base.FloatPtr(1), Max: base.FloatPtr(65535), Label: "Port", Order: 2, Widget: registry.WidgetNumber},
			"user":       {Type: "string", Default: "", Label: "User", Order: 3, Widget: registry.WidgetText},
			"password":   {Type: "string", Default: "", Label: "Password", Order: 4, Widget: registry.WidgetCredential},
			"privateKey": {Type: "string", Default: "", Label: "Private key", Order: 5, Widget: registry.WidgetCredential, Multiline: true, Description: "Instead of the password, or as well"},
			"passphrase": {Type: "string", Default: "", Label: "Passphrase of the key", Order: 6, Widget: registry.WidgetCredential},
			"hostKeys":   {Type: "array", Default: []any{}, Label: "Keys of the server", Order: 7, Widget: registry.WidgetStringList, Placeholder: "SHA256:…", Description: "See Help; without one nothing is sent"},
			"folder":     {Type: "string", Default: "", Label: "Folder", Order: 8, Widget: registry.WidgetText, Placeholder: "/exchange/plant1", Description: "Flows do not leave it"},
			"outdated":   {Type: "boolean", Default: false, Label: "Allow outdated encryption", Order: 9, Widget: registry.WidgetBoolean, Description: "Only for old servers"},
		}},
		Help: "**A server for `sftp` and `sftp in`.** All nodes share one connection. It is made when it is needed and closed after a minute without work.\n\n" +
			"**Keys of the server.** They make sure that the password goes to the right server. Leave the list empty at first, deploy and use the server once: the error names its key, `SHA256:…`. Compare it with what the operator of the server tells you, then enter it here. A line of `known_hosts` or a `.pub` file works, too. Enter the new key as well before the operator changes it.\n\n" +
			"**Login** with a password or a private key (PEM or OpenSSH). Programs that need FTP or FTPS are something else; this is only for SFTP.\n\n" + base.NetworkHelp,
	}, func() registry.Node { return &SFTPServer{} })
	register(registry.NodeMetadata{
		Type: configTypes[kindS3], Name: "S3 bucket", Description: "A bucket of Amazon S3 or a compatible server", Category: "config", Icon: "archive", Tags: []string{"config", "s3", "bucket", "aws", "minio", "object", "storage"},
		ConfigSchema: registry.Schema{Required: []string{"bucket", "accessKey"}, Properties: map[string]registry.Property{
			"url":          {Type: "string", Default: "", Label: "Address", Order: 1, Widget: registry.WidgetText, Placeholder: "https://minio.example.com:9000", Description: "Empty: Amazon S3"},
			"region":       {Type: "string", Default: "us-east-1", Label: "Region", Order: 2, Widget: registry.WidgetText, Placeholder: "eu-central-1"},
			"bucket":       {Type: "string", Default: "", Label: "Bucket", Order: 3, Widget: registry.WidgetText},
			"accessKey":    {Type: "string", Default: "", Label: "Access key", Order: 4, Widget: registry.WidgetText},
			"secretKey":    {Type: "string", Default: "", Label: "Secret key", Order: 5, Widget: registry.WidgetCredential},
			"folder":       {Type: "string", Default: "", Label: "Folder", Order: 6, Widget: registry.WidgetText, Placeholder: "plant1", Description: "Flows do not leave it"},
			"bucketInHost": {Type: "boolean", Default: false, Label: "The bucket is part of the host name", Order: 7, Widget: registry.WidgetBoolean, Description: "Some providers need https://bucket.server"},
			"tls":          {Type: "string", Default: "", Label: "TLS configuration", Order: 8, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"tls-config"}, Description: "Only for certificates of your own"},
			"proxy":        {Type: "string", Default: "", Label: "Proxy", Order: 9, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"http proxy"}},
		}},
		Help: "**A bucket for `s3` and `s3 in`**: Amazon S3, MinIO and other servers with the same protocol. The bucket must exist.\n\n" +
			"Give flows a key of their own that may do only what they need. `s3 in` needs the right to list the bucket, to read, and to write and remove for moving files. S3 cannot move files: the node copies and then removes them.\n\n" +
			"Some providers want their own region name; for many servers of your own any one will do.\n\n" + base.NetworkHelp,
	}, func() registry.Node { return &S3Bucket{} })
}
