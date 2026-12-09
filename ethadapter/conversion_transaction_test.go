package ethadapter_test

import (
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
)

func transactionModelBranch(t *testing.T, union any) reflect.Value {
	t.Helper()
	value := reflect.ValueOf(union).Elem()
	for i := range value.NumField() {
		if !value.Field(i).IsNil() {
			return value.Field(i).Elem()
		}
	}
	t.Fatal("fixture has no transaction branch")
	return reflect.Value{}
}

func setTransactionText(t *testing.T, branch reflect.Value, field, text string) {
	t.Helper()
	value := branch.FieldByName(field)
	if !value.IsValid() {
		t.Fatalf("fixture has no %s", field)
	}
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			value.Set(reflect.New(value.Type().Elem()))
		}
		value = value.Elem()
	}
	value.SetString(text)
}

func requireTransactionFieldError(t *testing.T, input *ethapi.Transaction, field string) {
	t.Helper()
	got, _, err := ethadapter.ToGethTransaction(input)
	var conversion *ethadapter.ConversionError
	if got != nil || !errors.As(err, &conversion) || conversion.Field != field {
		t.Fatalf("field %s: transaction=%v error=%v", field, got, err)
	}
}

func TestDirectTransactionValidatesEveryBranchAndOmittedField(t *testing.T) {
	mutations := []struct {
		field, text, errorField string
	}{
		{"Type", "0x7f", "type"},
		{"Nonce", "0x10000000000000000", "nonce"},
		{"Gas", "0x10000000000000000", "gas"},
		{"Value", "0x00", "value"},
		{"Input", "0x0", "input"},
		{"R", "0x00", "r"},
		{"S", "0x00", "s"},
		{"To", "0x1", "to"},
		{"From", "0x1", "from"},
		{"Hash", common.HexToHash("0xdead").Hex(), "hash"},
		{"BlockHash", "0x1", "blockHash"},
		{"BlockNumber", "0x00", "blockNumber"},
		{"BlockTimestamp", "0x00", "blockTimestamp"},
		{"TransactionIndex", "0x00", "transactionIndex"},
		{"GasPrice", "0x00", "gasPrice"},
		{"ChainId", "0x00", "chainId"},
	}
	for _, tx := range contractSignedTransactions(t) {
		t.Run(fmt.Sprintf("type%d", tx.Type()), func(t *testing.T) {
			for _, mutation := range mutations {
				t.Run(mutation.field, func(t *testing.T) {
					input := contractTransaction(t, tx)
					setTransactionText(t, transactionModelBranch(t, input), mutation.field, mutation.text)
					requireTransactionFieldError(t, input, mutation.errorField)
				})
			}
			for _, field := range []string{"R", "S"} {
				t.Run("invalid_signature_"+field, func(t *testing.T) {
					input := contractTransaction(t, tx)
					setTransactionText(t, transactionModelBranch(t, input), field, "0x0")
					requireTransactionFieldError(t, input, "signature")
				})
			}
			input := contractTransaction(t, tx)
			branch := transactionModelBranch(t, input)
			for _, field := range []string{"BlockHash", "BlockNumber", "BlockTimestamp", "TransactionIndex"} {
				branch.FieldByName(field).SetZero()
			}
			if tx.Type() == types.LegacyTxType {
				branch.FieldByName("ChainId").SetZero()
			} else {
				branch.FieldByName("V").SetZero()
			}
			got, _, err := ethadapter.ToGethTransaction(input)
			if err != nil || got.Hash() != tx.Hash() {
				t.Fatalf("nullable query context changed signed payload: %v", err)
			}
		})
	}
}

func TestDirectTransactionSignatureParityAndLegacyChainID(t *testing.T) {
	transactions := contractSignedTransactions(t)
	input := contractTransaction(t, transactions[0])
	chainID := ethapi.Quantity("0x2")
	input.SignedLegacyTransaction.ChainId = &chainID
	requireTransactionFieldError(t, input, "chainId")
	for _, v := range []string{"0x0", "0x1a", "0x1d", "0x22"} {
		input := contractTransaction(t, transactions[0])
		input.SignedLegacyTransaction.V = ethapi.Quantity(v)
		input.SignedLegacyTransaction.ChainId = nil
		requireTransactionFieldError(t, input, "signature")
	}
	for _, tx := range transactions[1:] {
		for _, test := range []struct{ field, value, errorField string }{
			{"YParity", "0x2", "yParity"},
			{"YParity", "0xA", "yParity"},
			{"V", "0x2", "v"},
			{"V", "0x000", "v"},
		} {
			t.Run(fmt.Sprintf("type%d_%s_%s", tx.Type(), test.field, test.value), func(t *testing.T) {
				input := contractTransaction(t, tx)
				setTransactionText(t, transactionModelBranch(t, input), test.field, test.value)
				requireTransactionFieldError(t, input, test.errorField)
			})
		}
		input := contractTransaction(t, tx)
		branch := transactionModelBranch(t, input)
		parity := branch.FieldByName("YParity").String()
		other := "0x1"
		if parity == "0x1" {
			other = "0x0"
		}
		setTransactionText(t, branch, "V", other)
		requireTransactionFieldError(t, input, "v")
		input = contractTransaction(t, tx)
		branch = transactionModelBranch(t, input)
		setTransactionText(t, branch, "YParity", "0x0"+parity[2:])
		setTransactionText(t, branch, "V", "0x0"+parity[2:])
		got, _, err := ethadapter.ToGethTransaction(input)
		if err != nil || got.Hash() != tx.Hash() {
			t.Fatalf("padded signature byte changed type %d: %v", tx.Type(), err)
		}
	}
}

func TestDirectTransactionValidatesNestedFieldsAndProtocolWidths(t *testing.T) {
	transactions := contractSignedTransactions(t)
	for _, tx := range transactions[1:] {
		for _, test := range []struct{ field, errorField string }{
			{"MaxFeePerGas", "maxFeePerGas"}, {"MaxPriorityFeePerGas", "maxPriorityFeePerGas"},
		} {
			if tx.Type() == types.AccessListTxType {
				continue
			}
			input := contractTransaction(t, tx)
			setTransactionText(t, transactionModelBranch(t, input), test.field, "0x00")
			requireTransactionFieldError(t, input, test.errorField)
		}
		for _, mutation := range []string{"null_access", "address", "null_keys", "key"} {
			t.Run(fmt.Sprintf("type%d_%s", tx.Type(), mutation), func(t *testing.T) {
				input := contractTransaction(t, tx)
				access := transactionModelBranch(t, input).FieldByName("AccessList")
				field := "accessList"
				switch mutation {
				case "null_access":
					access.SetZero()
				case "address":
					access.Index(0).FieldByName("Address").SetString("0x1")
					field = "accessList.address"
				case "null_keys":
					access.Index(0).FieldByName("StorageKeys").SetZero()
					field = "accessList.storageKeys"
				case "key":
					access.Index(0).FieldByName("StorageKeys").Index(0).SetString("0x1")
					field = "accessList.storageKeys"
				}
				requireTransactionFieldError(t, input, field)
			})
		}
	}
	overflow := "0x1" + strings.Repeat("0", 64)
	for _, tx := range transactions[3:] {
		fields := []struct{ name, errorField string }{
			{"ChainId", "chainId"}, {"Value", "value"}, {"R", "r"}, {"S", "s"},
			{"MaxFeePerGas", "maxFeePerGas"}, {"MaxPriorityFeePerGas", "maxPriorityFeePerGas"},
		}
		if tx.Type() == types.BlobTxType {
			fields = append(fields, struct{ name, errorField string }{"MaxFeePerBlobGas", "maxFeePerBlobGas"})
		}
		for _, field := range fields {
			t.Run(fmt.Sprintf("type%d_overflow_%s", tx.Type(), field.name), func(t *testing.T) {
				input := contractTransaction(t, tx)
				setTransactionText(t, transactionModelBranch(t, input), field.name, overflow)
				requireTransactionFieldError(t, input, field.errorField)
			})
		}
	}
	for _, malformed := range []bool{false, true} {
		input := contractTransaction(t, transactions[3])
		if malformed {
			input.Signed4844Transaction.BlobVersionedHashes[0] = "0x1"
		} else {
			input.Signed4844Transaction.BlobVersionedHashes = nil
		}
		requireTransactionFieldError(t, input, "blobVersionedHashes")
	}
	input := contractTransaction(t, transactions[3])
	input.Signed4844Transaction.MaxFeePerBlobGas = "0x00"
	requireTransactionFieldError(t, input, "maxFeePerBlobGas")
	input = contractTransaction(t, transactions[4])
	input.Signed7702Transaction.AuthorizationList = nil
	requireTransactionFieldError(t, input, "authorizationList")
	for _, test := range []struct{ field, value, errorField string }{
		{"Address", "0x1", "address"}, {"ChainId", overflow, "chainId"},
		{"Nonce", "0x10000000000000000", "nonce"}, {"R", overflow, "r"}, {"S", overflow, "s"},
		{"ChainId", "0x00", "chainId"}, {"Nonce", "0x00", "nonce"}, {"R", "0x00", "r"}, {"S", "0x00", "s"},
		{"YParity", "0x2", "yParity"}, {"YParity", "0xA", "yParity"},
	} {
		t.Run("authorization_"+test.field+"_"+test.value, func(t *testing.T) {
			input := contractTransaction(t, transactions[4])
			auth := reflect.ValueOf(&input.Signed7702Transaction.AuthorizationList[0]).Elem()
			setTransactionText(t, auth, test.field, test.value)
			requireTransactionFieldError(t, input, "authorizationList."+test.errorField)
		})
	}
}

func TestDirectTransactionUnionAndOmissionContract(t *testing.T) {
	transactions := contractSignedTransactions(t)
	inputs := make([]*ethapi.Transaction, len(transactions))
	for i, tx := range transactions {
		inputs[i] = contractTransaction(t, tx)
		_, report, err := ethadapter.ToGethTransaction(inputs[i])
		if err != nil {
			t.Fatal(err)
		}
		want := []ethadapter.ConversionOmission{}
		for _, field := range []string{"from", "blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
			want = append(want, ethadapter.ConversionOmission{Field: field, Reason: "RPC context is not carried by types.Transaction"})
		}
		if tx.Type() >= types.DynamicFeeTxType {
			want = append(want, ethadapter.ConversionOmission{Field: "gasPrice", Reason: "effective RPC gas price is not a signed dynamic-fee transaction field"})
		}
		if tx.Type() == types.BlobTxType {
			want = append(want, ethadapter.ConversionOmission{Field: "blobSidecar", Reason: "ethapi exposes signed blob hashes but does not carry a blob sidecar"})
		}
		if !reflect.DeepEqual(report.Omissions, want) {
			t.Fatalf("type%d omission contract changed: %+v", tx.Type(), report.Omissions)
		}
		if tx.Type() == types.BlobTxType || tx.Type() == types.SetCodeTxType {
			transactionModelBranch(t, inputs[i]).FieldByName("GasPrice").SetZero()
			got, report, err := ethadapter.ToGethTransaction(inputs[i])
			if err != nil || got.Hash() != tx.Hash() {
				t.Fatalf("optional gasPrice changed signed payload: %v", err)
			}
			for _, omission := range report.Omissions {
				if omission.Field == "gasPrice" {
					t.Fatal("absent optional gasPrice reported as present")
				}
			}
		}
	}
	requireTransactionFieldError(t, &ethapi.Transaction{}, "value")
	for i := range inputs {
		for j := i + 1; j < len(inputs); j++ {
			input := *inputs[i]
			left, right := reflect.ValueOf(&input).Elem(), reflect.ValueOf(inputs[j]).Elem()
			for field := range right.NumField() {
				if !right.Field(field).IsNil() {
					left.Field(field).Set(right.Field(field))
				}
			}
			requireTransactionFieldError(t, &input, "value")
		}
	}
}

func TestDirectTransactionAcceptsConstructorAddressDomain(t *testing.T) {
	for _, tx := range contractSignedTransactions(t) {
		input := contractTransaction(t, tx)
		branch := transactionModelBranch(t, input)
		for _, field := range []string{"From", "To"} {
			value := branch.FieldByName(field)
			for value.Kind() == reflect.Pointer {
				value = value.Elem()
			}
			value.SetString("0x" + strings.ToUpper(value.String()[2:]))
		}
		if tx.Type() != types.LegacyTxType {
			address := branch.FieldByName("AccessList").Index(0).FieldByName("Address")
			address.SetString("0x" + strings.ToUpper(address.String()[2:]))
		}
		if tx.Type() == types.SetCodeTxType {
			address := &input.Signed7702Transaction.AuthorizationList[0].Address
			*address = ethapi.Address("0x" + strings.ToUpper(string(*address)[2:]))
		}
		got, _, err := ethadapter.ToGethTransaction(input)
		if err != nil || got.Hash() != tx.Hash() {
			t.Fatalf("constructor-valid address case rejected for type%d: %v", tx.Type(), err)
		}
	}
}

func TestDirectTransactionCreationOmittedAndNullDestination(t *testing.T) {
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []types.TxData{
		&types.LegacyTx{GasPrice: big.NewInt(1), Value: big.NewInt(0)},
		&types.AccessListTx{ChainID: big.NewInt(1), GasPrice: big.NewInt(1), Value: big.NewInt(0), AccessList: types.AccessList{}},
		&types.DynamicFeeTx{ChainID: big.NewInt(1), GasTipCap: big.NewInt(1), GasFeeCap: big.NewInt(2), Value: big.NewInt(0), AccessList: types.AccessList{}},
	} {
		tx, err := types.SignTx(types.NewTx(payload), types.LatestSignerForChainID(big.NewInt(1)), key)
		if err != nil {
			t.Fatal(err)
		}
		for _, omitted := range []bool{false, true} {
			input := contractTransaction(t, tx)
			if omitted {
				transactionModelBranch(t, input).FieldByName("To").SetZero()
			}
			got, _, err := ethadapter.ToGethTransaction(input)
			if err != nil || got.To() != nil || got.Hash() != tx.Hash() {
				t.Fatalf("creation destination changed for type%d omitted=%t: %v", tx.Type(), omitted, err)
			}
		}
	}
}

func TestDirectBlockTransactionUnionAndMandatoryContext(t *testing.T) {
	transactions := contractSignedTransactions(t)
	head := contractBaseHeader()
	head.TxHash = types.DeriveSha(types.Transactions(transactions), trie.NewStackTrie(nil))
	for index, tx := range transactions {
		for _, field := range []string{"BlockHash", "BlockNumber", "BlockTimestamp", "TransactionIndex", "Type"} {
			t.Run(fmt.Sprintf("type%d_%s", tx.Type(), field), func(t *testing.T) {
				input := contractBlock(t, head, transactions, nil, nil)
				item := &(*input.Transactions.FullTransactions)[index]
				setTransactionText(t, transactionModelBranch(t, item), field, "")
				got, _, err := ethadapter.ToGethBlock(input, nil)
				if got != nil {
					t.Fatal("malformed mandatory block transaction context accepted")
				}
				requireConversionError(t, err)
			})
		}
	}
	for _, multiple := range []bool{false, true} {
		input := contractBlock(t, head, transactions, nil, nil)
		rows := *input.Transactions.FullTransactions
		if multiple {
			rows[0].Signed2930Transaction = rows[1].Signed2930Transaction
		} else {
			rows[0] = ethapi.BlockTransaction{}
		}
		got, _, err := ethadapter.ToGethBlock(input, nil)
		var conversion *ethadapter.ConversionError
		if got != nil || !errors.As(err, &conversion) || conversion.Field != "value" || conversion.Reason != "invalid union" {
			t.Fatalf("invalid block transaction union accepted: %v", err)
		}
	}
}
